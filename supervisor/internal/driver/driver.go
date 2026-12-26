// Package driver takes the messages to agents as turns, dispatches the
// queued turns, runs each in its session's sandbox and records the events
// that the sandbox's runner reports.
package driver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/metrics"
	"aviary/supervisor/internal/objects"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

const (
	// recheck is how often queued turns are dispatched without a Wake, so
	// that a failed dispatch is retried.
	recheck = 5 * time.Second
	// nextTurns bounds each of the two groups read for dispatch.
	nextTurns = 1000
	// lulled caps idle suspensions per sweep.
	lulled = 1000
	// Dispatch allows one placing interval for sandbox creation and
	// another to observe worker assignment. The restore can take longer.
	placing = time.Second
	// booking is how often a dispatch checks whether a worker took a waking
	// sandbox.
	booking = 50 * time.Millisecond
	// sampling is how often the runner of a turn reports how much of the
	// sandbox's CPU and memory is in use, and counts time without progress.
	sampling = 2 * time.Second
	// Sweep is the default interval for turn recovery and lease renewal.
	Sweep = 10 * time.Second
	// CancelGrace bounds cancellation and stop confirmation.
	CancelGrace = 30 * time.Second
	// Recovery is how long a runner can be out of reach, or an answer without
	// its confirmation, before the turn or the background work is given up.
	Recovery = 30 * time.Minute
)

// Sandboxes manages the sandbox of each session. It is implemented by
// *sandbox.Client.
type Sandboxes interface {
	WorkerPlaces(ctx context.Context, harness string) (int, error)
	Create(ctx context.Context, request sandbox.Request) (string, error)
	SetEgress(ctx context.Context, name string, egress sandbox.Egress) error
	Sandbox(ctx context.Context, name string) (sandbox.Sandbox, error)
	WalkSandboxes(ctx context.Context, atespaces []string, visit func(sandbox.Sandbox)) error
	Resume(ctx context.Context, name string) (sandbox.Sandbox, error)
	Suspend(ctx context.Context, name string, durable bool) (sandbox.Sandbox, error)
	Revert(ctx context.Context, name string) (sandbox.Sandbox, error)
	Delete(ctx context.Context, name, uid string) error
	Draining(ctx context.Context, atespaces []string) ([]sandbox.Assignment, error)
	Runner(name string) *sandbox.Runner
}

type Config struct {
	// Harnesses are the harnesses that agents can use, by name.
	Harnesses map[string]sandbox.Harness
	// Hosts are the hosts that sandboxes may reach, besides the host that
	// Localhost names: a model provider or an MCP server at another host is
	// not reached.
	Hosts []sandbox.Host
	// Localhost, if not empty, is the host that sandboxes reach in place of
	// localhost or a loopback address in a model provider's or an MCP
	// server's URL.
	Localhost string
	// Idle is how long a session's sandbox may go without a running turn
	// before it is put to sleep. A turn may wait for a person that long
	// before its sandbox is put to sleep. Zero keeps idle sandboxes awake
	// until another sandbox needs their room or their worker goes away.
	Idle time.Duration
	// Retention is how long a session is kept after it opens or receives
	// a message. Zero disables expiration.
	Retention time.Duration
	// MaxStartup limits the time from dispatch until the harness is ready for
	// the message, which includes waking the sandbox on its worker. Zero means
	// no limit.
	MaxStartup time.Duration
	// MaxTurn limits the time a turn runs after it is dispatched, not
	// counting the time that it waits for a person. Zero means no limit.
	MaxTurn time.Duration
	// MaxStall limits the time a turn goes without progress, which its runner
	// counts. Zero means no limit.
	MaxStall time.Duration
	// Batch is how long a runner gathers what an agent says or thinks
	// before it reports it as one event: a harness sends it a piece at a
	// time, as its model does. Zero has each piece reported as it comes.
	Batch time.Duration
	// MaxQueueWait limits the time a turn may be queued before it expires.
	// Zero means no limit.
	MaxQueueWait time.Duration
	// MaxQueuedTurns limits the number of queued turns, and
	// MaxQueuedTurnsPerSender those of one signed-in sender, who then also
	// leaves a part of the queue to others. Zero means no limit.
	MaxQueuedTurns, MaxQueuedTurnsPerSender int
	// MaxActiveSessionsPerSender limits the sandboxes that the work of one
	// signed-in sender keeps on the workers at once. The sender then also
	// leaves the last place to others. Zero means no limit.
	MaxActiveSessionsPerSender int
	// Storage limits new work by creation rate and retained bytes per sender.
	Storage store.StorageLimits
	// MaxMessageBytes limits the size of a request that sends an agent a
	// message.
	MaxMessageBytes int64
	// MaxFileBytes limits the size of a file that a client uploads for a
	// message to name.
	MaxFileBytes int64
	// UnnamedFile is how long a file that no message names is kept.
	UnnamedFile time.Duration
	// Objects is the object storage that keeps the files of messages.
	Objects *objects.Store
	// SandboxAPI is the URL at which sandboxes reach the API, to call other
	// agents over A2A, or empty if they do not. Substrate's egress gateway
	// puts a token that it signs for the sandbox into their requests to it,
	// with the URL as its audience.
	SandboxAPI string
	// MaxAgentDepth limits how many agents a chain of agents that call each
	// other may hold below the session that a client opened.
	MaxAgentDepth int
	// Sweep, CancelGrace, Recovery and SurfaceAwake default to the constants
	// of the same name.
	Sweep        time.Duration
	CancelGrace  time.Duration
	Recovery     time.Duration
	SurfaceAwake time.Duration
}

type Driver struct {
	config    Config
	sandboxes Sandboxes
	store     *store.Store
	events    *events.Streams
	metrics   *metrics.Metrics
	wake      chan struct{}
	receive   chan uuid.UUID

	lastDispatch atomic.Int64
	lastSweep    atomic.Int64
	lastRenewal  atomic.Int64

	mu        sync.Mutex
	following map[uuid.UUID]*follower
	inflight  sync.WaitGroup
	nextProbe time.Time
	// sandboxTold is how this Supervisor told that the sandbox of each turn
	// is readied, for the turns that are queued or that it follows.
	sandboxTold map[uuid.UUID]string
}

// New returns a Driver that runs turns in sandboxes.
func New(config Config, sandboxes Sandboxes, st *store.Store, ev *events.Streams, m *metrics.Metrics) *Driver {
	if config.Sweep == 0 {
		config.Sweep = Sweep
	}
	if config.CancelGrace == 0 {
		config.CancelGrace = CancelGrace
	}
	if config.Recovery == 0 {
		config.Recovery = Recovery
	}
	if config.SurfaceAwake == 0 {
		config.SurfaceAwake = SurfaceAwake
	}
	return &Driver{
		config: config, sandboxes: sandboxes, store: st.WithStorageLimits(config.Storage), events: ev, metrics: m,
		receive: make(chan uuid.UUID, 64), wake: make(chan struct{}, 1), following: map[uuid.UUID]*follower{}, sandboxTold: map[uuid.UUID]string{},
	}
}

// HasHarness reports whether the named harness is configured.
func (d *Driver) HasHarness(name string) bool {
	_, found := d.config.Harnesses[name]
	return found
}

// Harnesses returns the names of the configured harnesses, sorted.
func (d *Driver) Harnesses() []string {
	return slices.Sorted(maps.Keys(d.config.Harnesses))
}

// Localhost returns the host that sandboxes reach in place of localhost or a
// loopback address in an endpoint's URL, or "" if the installation names
// none and sandboxes do not reach such a URL.
func (d *Driver) Localhost() string {
	return d.config.Localhost
}

// Allows reports whether the installation lets sandboxes reach the host: one
// of its allowed hosts, or the host that it names in place of localhost, at
// any port.
func (d *Driver) Allows(host sandbox.Host) bool {
	if d.config.Localhost != "" && host.Name == d.config.Localhost {
		return true
	}
	return slices.ContainsFunc(d.config.Hosts, func(allowed sandbox.Host) bool { return allowed.Matches(host) })
}

// MaxMessageBytes returns the limit on the size of a request that sends an
// agent a message.
func (d *Driver) MaxMessageBytes() int64 {
	return d.config.MaxMessageBytes
}

// Wake has the driver dispatch queued turns soon. It does not block.
func (d *Driver) Wake() {
	poke(d.wake)
}

// SandboxAPI is the address covered by the sandbox gateway's credentials.
func (d *Driver) SandboxAPI() string { return d.config.SandboxAPI }

// MaxAgentDepth returns how many agents a chain of agents may hold below the
// session that a client opened.
func (d *Driver) MaxAgentDepth() int {
	return d.config.MaxAgentDepth
}

// Accept announces and schedules the turn only after its submission commits.
func (d *Driver) Accept(ctx context.Context, in store.Submission) (store.Turn, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return store.Turn{}, err
	}
	limits := store.Limits{Queued: d.config.MaxQueuedTurns, QueuedPerSender: d.config.MaxQueuedTurnsPerSender}
	if in.Waiter != uuid.Nil {
		if limits.Places, limits.PlacesPerSender, err = d.places(ctx, in.Sender, ""); err != nil {
			return store.Turn{}, err
		}
	}
	_, turn, queued, err := d.store.Submit(ctx, id, in, limits)
	if err != nil {
		return store.Turn{}, err
	}
	d.metrics.Accepted(queued)
	told := events.SessionTold{Turn: id, Seq: turn.Seq, SenderName: in.Name}
	if !turn.Sender.IsZero() {
		told.Sender = &turn.Sender
	}
	// The turn runs without it: a client that follows the session misses it.
	if err := d.events.TellSession(ctx, turn.SessionID, told); err != nil {
		slog.ErrorContext(ctx, "tell the session of a turn", "session", turn.SessionID, "turn", id, "error", err)
	}
	d.Wake()
	return turn, nil
}

// Refused counts admission failures after checking for an earlier submission.
func (d *Driver) Refused(err error) {
	switch {
	case errors.Is(err, store.ErrDelegation), errors.Is(err, store.ErrDelegated), errors.Is(err, store.ErrDelegationDepth):
		d.metrics.Refused(metrics.DelegationLimit)
	case errors.Is(err, store.ErrDeadlock):
		d.metrics.Refused(metrics.DelegationDeadlock)
	case errors.Is(err, store.ErrStorageFull):
		d.metrics.Refused(metrics.StorageFull)
	case errors.Is(err, store.ErrStorageRate):
		d.metrics.Refused(metrics.StorageRate)
	case errors.Is(err, store.ErrQueueFull):
		d.metrics.Refused(metrics.QueueFull)
	case errors.Is(err, store.ErrSenderQueueFull):
		d.metrics.Refused(metrics.SenderQueueFull)
	}
}

// Cancel asks the turn to stop at the request of by, who is named name, or
// at no one's: a queued turn ends at once, and a dispatched one when its
// harness has stopped. It returns the turn, and the errors of
// store.CancelTurn.
func (d *Driver) Cancel(ctx context.Context, id uuid.UUID, by store.Person, name string) (store.Turn, error) {
	turn, changed, err := d.store.CancelTurn(ctx, id, by, name)
	if err != nil || !changed {
		return turn, err
	}
	if turn.EndedAt != nil {
		d.ended(ctx, turn, uuid.Nil)
		return turn, nil
	}
	// If this fails, the next sweep of the turn's follower signals it.
	if err := d.events.AnnounceCancel(ctx, id); err != nil {
		slog.ErrorContext(ctx, "announce the cancellation of a turn", "turn", id, "error", err)
	}
	return turn, nil
}

// EndSession ends the session, deletes its sandbox and returns the session.
// If the sandbox cannot be deleted, the session has still ended, and
// maintenance deletes the sandbox later. A quarantined turn does not keep the
// session from ending, and ends itself once a sweep finds the sandbox gone.
func (d *Driver) EndSession(ctx context.Context, id uuid.UUID) (store.Session, error) {
	session, err := d.store.EndSession(ctx, id, "")
	if err != nil {
		return session, err
	}
	if session.Sandbox != "" {
		if err := d.discard(ctx, session); err != nil {
			slog.ErrorContext(ctx, "delete sandbox of ended session", "session", id, "sandbox", session.Sandbox, "error", err)
		}
	}
	return d.store.Session(ctx, id)
}

// DeleteAgent ends the agent's sessions and removes their sandboxes.
func (d *Driver) DeleteAgent(ctx context.Context, id uuid.UUID) (store.Agent, error) {
	agent, ended, err := d.store.DeleteAgent(ctx, id)
	if err != nil {
		return store.Agent{}, err
	}
	for _, session := range ended {
		if session.Sandbox != "" {
			if err := d.discard(ctx, session); err != nil {
				slog.ErrorContext(ctx, "delete sandbox of ended session", "session", session.ID, "sandbox", session.Sandbox, "error", err)
			}
		}
	}
	return agent, nil
}

// discard deletes the sandbox of a session that has ended. It gives up after a
// while, since a node out of reach can hold up the deletion for minutes, and
// maintenance tries again.
func (d *Driver) discard(ctx context.Context, session store.Session) error {
	ctx, done := context.WithTimeout(ctx, max(storeTimeout, d.config.Sweep))
	defer done()
	// An idle suspension can still be finishing when the session ends.
	return d.patiently(ctx, func() error {
		_, err := d.deleteSandbox(ctx, session.ID, session.Sandbox, session.SandboxUID)
		return err
	})
}

// Keep the session's reference for retries until the observed UID is gone.
func (d *Driver) deleteSandbox(ctx context.Context, sessionID uuid.UUID, name, uid string) (bool, error) {
	if err := d.sandboxes.Delete(ctx, name, uid); err != nil {
		return false, fmt.Errorf("delete sandbox of session %s: %w", sessionID, err)
	}
	return d.store.ClearSandbox(ctx, sessionID, name, uid)
}

// Ready reports recent progress even on an idle installation. Probes do
// not compete with turns for database connections or event log requests.
func (d *Driver) Ready() bool {
	now := time.Now()
	cutoff := now.Add(-d.lease()).UnixNano()
	return d.lastDispatch.Load() > now.Add(-3*recheck).UnixNano() &&
		d.lastSweep.Load() > cutoff && d.lastRenewal.Load() > cutoff
}

// Run dispatches queued turns and follows them until ctx is done, including
// turns queued while no Supervisor ran. It also takes over turns whose
// Supervisor is gone.
func (d *Driver) Run(ctx context.Context) {
	var loops sync.WaitGroup
	loops.Go(func() {
		d.events.WatchCancels(ctx, func(turnID uuid.UUID) {
			d.tell(turnID, func(f *follower) chan struct{} { return f.stop })
		})
	})
	loops.Go(func() {
		d.events.WatchAnswers(ctx, func(turnID uuid.UUID) {
			d.tell(turnID, func(f *follower) chan struct{} { return f.answers })
		})
	})
	loops.Go(func() { d.dispatching(ctx) })
	// A previous configuration may still have work to hand over.
	loops.Go(func() { d.receivers(ctx) })

	// Neither a slow sandbox nor a scan of all dispatched turns may
	// delay renewal of the turns this Supervisor already follows.
	loops.Go(func() { every(ctx, lookEvery*d.config.Sweep, d.maintain) })
	loops.Go(func() { every(ctx, lookEvery*d.config.Sweep, func(ctx context.Context) { d.cleanSessions(ctx, nil) }) })
	loops.Go(func() {
		d.sweep(ctx)
		every(ctx, d.config.Sweep, d.sweep)
	})
	d.lastRenewal.Store(time.Now().UnixNano())
	every(ctx, d.config.Sweep, d.renew)
	loops.Wait()
	// Only the loops start followers, or wake sandboxes up beside them.
	d.inflight.Wait()
}

// A slow pass may miss ticks, but never overlaps the next pass.
func every(ctx context.Context, interval time.Duration, pass func(context.Context)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		select {
		case <-ticker.C:
			pass(ctx)
		case <-ctx.Done():
			return
		}
	}
}

// expire ends the turns that have been queued for longer than MaxQueueWait.
func (d *Driver) expire(ctx context.Context) {
	if d.config.MaxQueueWait == 0 {
		return
	}
	turns, err := d.store.ExpireTurns(ctx, d.config.MaxQueueWait)
	if err != nil {
		slog.ErrorContext(ctx, "expire turns", "error", err)
		return
	}
	for _, turn := range turns {
		d.ended(ctx, turn, uuid.Nil)
	}
}

// lookEvery is the maintenance interval in units of Sweep.
const lookEvery = 6

func (d *Driver) maintain(ctx context.Context) {
	if err := d.store.DropExpiredPlaces(ctx); err != nil {
		slog.ErrorContext(ctx, "drop expired worker places", "error", err)
	}
	d.look(ctx)
	d.prune(ctx)
}

// sweep takes over dispatched turns that nobody follows and repeats
// cancellation and answer signals in case an announcement was missed.
func (d *Driver) sweep(ctx context.Context) {
	turns, err := d.store.DispatchedTurns(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "read dispatched turns", "error", err)
		return
	}
	d.mu.Lock()
	probe := !time.Now().Before(d.nextProbe)
	if probe {
		d.nextProbe = time.Now().Add(max(time.Second, lookEvery*d.config.Sweep))
	}
	d.mu.Unlock()
	for _, turn := range turns {
		if turn.Rarely && !probe {
			continue
		}
		d.follow(ctx, turn.ID)
		if turn.Cancelling > 0 {
			d.tell(turn.ID, func(f *follower) chan struct{} { return f.stop })
		}
		if turn.CheckInput {
			d.tell(turn.ID, func(f *follower) chan struct{} { return f.answers })
		}
	}
	// Even a successful renewal says nothing about granting a new
	// lease or appending output when the log is full.
	check, cancel := context.WithTimeout(ctx, min(time.Second, d.config.Sweep/2))
	defer cancel()
	if err := d.events.CheckWrites(check); err != nil {
		if ctx.Err() == nil {
			slog.WarnContext(ctx, "check event log writes", "error", err)
		}
		return
	}
	d.lastSweep.Store(time.Now().UnixNano())
}

// end reports whether this follower ended the turn.
func (d *Driver) end(ctx context.Context, r *run, outcome store.Outcome) bool {
	turnID := r.turn.ID
	write, done := context.WithTimeout(ctx, storeTimeout)
	turn, err := d.store.FinishTurnRecord(write, r.follower.id, r.turn.Checkpoint, nil, outcome)
	done()
	if err != nil {
		slog.ErrorContext(ctx, "end turn", "turn", turnID, "error", err)
		return false
	}
	d.ended(ctx, turn, r.follower.id)
	return true
}

// ended runs only after the outcome and final checkpoint commit.
// A queued turn has no writer and subscribers reconcile it from the database.
func (d *Driver) ended(ctx context.Context, turn store.Turn, writer uuid.UUID) {
	slog.InfoContext(ctx, "turn ended", "turn", turn.ID, "state", turn.State)
	// The next turn of the session, if one is queued, may leave the queue.
	d.Wake()
	d.tell(turn.SessionID, func(f *follower) chan struct{} { return f.answers })
	if turn.StartedAt == nil {
		d.readied(ctx, turn.SessionID, turn.ID, events.SandboxEnded)
	}
	if writer != uuid.Nil {
		if err := d.events.PublishLast(ctx, turn, writer, turn.LastOutputSeq, d.cancellerOf(ctx, turn)); err != nil {
			slog.WarnContext(ctx, "publish turn end", "turn", turn.ID, "error", err)
		}
	}
	harness, err := d.store.TurnHarness(ctx, turn.ID)
	if err != nil {
		slog.ErrorContext(ctx, "read turn harness", "turn", turn.ID, "error", err)
		return
	}
	d.metrics.Ended(harness, turn)
}

// cancellerOf returns the name of who cancelled the turn, if the turn ended
// cancelled at someone's request and the store has their name.
func (d *Driver) cancellerOf(ctx context.Context, turn store.Turn) string {
	if turn.State != store.TurnCancelled || turn.CancelledBy.IsZero() {
		return ""
	}
	name, err := d.store.Name(ctx, turn.CancelledBy)
	if err != nil {
		slog.ErrorContext(ctx, "read the name of who cancelled a turn", "turn", turn.ID, "error", err)
	}
	return name
}

// poke signals told without blocking. A pending signal covers this one.
func poke(told chan struct{}) {
	select {
	case told <- struct{}{}:
	default:
	}
}
