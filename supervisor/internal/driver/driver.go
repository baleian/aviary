// Package driver takes the messages to agents as turns, dispatches the
// queued turns, runs each in its session's sandbox and records the events
// that the sandbox's runner reports.
package driver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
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
	// nextTurns is the number of queued turns that a dispatch looks at.
	nextTurns = 1000
	// lulled caps the number of idle sandboxes that one look puts to sleep,
	// and dropped the number of snapshots that it deletes.
	lulled  = 1000
	dropped = 100
	// placing is how long a dispatch waits to learn whether a worker took a
	// waking sandbox. Substrate assigns the sandbox to a worker before it
	// restores it there, and reports at once that no worker has room, so a
	// sandbox that is still asleep by then is left to its turn's follower.
	placing = time.Second
	// booking is how often a dispatch checks whether a worker took a waking
	// sandbox.
	booking = 50 * time.Millisecond
	// reporting is how often the runner of a turn reports how much of the
	// sandbox's CPU and memory is in use.
	reporting = 2 * time.Second
	// Sweep is the default interval between sweeps.
	Sweep = 10 * time.Second
	// CancelGrace is the default time that a cancelled turn has to stop by
	// itself before its sandbox is stopped.
	CancelGrace = 30 * time.Second
)

// Sandboxes manages the sandbox of each session. It is implemented by
// *sandbox.Client.
type Sandboxes interface {
	Create(ctx context.Context, request sandbox.Request) error
	SetEgress(ctx context.Context, name string, egress sandbox.Egress) error
	Sandbox(ctx context.Context, name string) (sandbox.Sandbox, error)
	Sandboxes(ctx context.Context, atespaces []string) ([]sandbox.Sandbox, error)
	Resume(ctx context.Context, name string) error
	Suspend(ctx context.Context, name string, durable bool) error
	Revert(ctx context.Context, name string) error
	Delete(ctx context.Context, name, uid string) error
	Tag(ctx context.Context, name, tag string) (string, error)
	CreateFrom(ctx context.Context, request sandbox.Request, tag string) error
	DeleteTag(ctx context.Context, tag string) error
	Draining(ctx context.Context, atespaces []string) ([]string, error)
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
	// Retention is how long a session is kept after its last message. After
	// that its sandbox is deleted, and the session ends. Zero keeps it until
	// the session is ended.
	Retention time.Duration
	// SnapshotRetention is how long the snapshot of an ended session's sandbox
	// is kept after the sandbox is deleted, from which the session can be
	// forked. Zero deletes the snapshot with the sandbox.
	SnapshotRetention time.Duration
	// MaxStartup limits the time from dispatch until the harness is ready for
	// the message, which includes waking the sandbox on its worker. Zero means
	// no limit.
	MaxStartup time.Duration
	// MaxTurn limits the time a turn runs after it is dispatched, not
	// counting the time that it waits for a person.
	MaxTurn time.Duration
	// Batch is how long a runner gathers what an agent says or thinks
	// before it reports it as one event: a harness sends it a piece at a
	// time, as its model does. Zero has each piece reported as it comes.
	Batch time.Duration
	// MaxQueueWait limits the time a turn may be queued before it expires.
	// Zero means no limit.
	MaxQueueWait time.Duration
	// MaxQueuedTurns limits the number of queued turns. Further messages are
	// refused. Zero means no limit.
	MaxQueuedTurns int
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
	// Sweep, CancelGrace and SurfaceAwake default to the constants of the
	// same name.
	Sweep        time.Duration
	CancelGrace  time.Duration
	SurfaceAwake time.Duration
}

type Driver struct {
	config Config
	// id identifies this Supervisor in the leases of the turns it follows.
	id        uuid.UUID
	sandboxes Sandboxes
	store     *store.Store
	events    *events.Streams
	metrics   *metrics.Metrics
	wake      chan struct{}
	sweeps    int

	mu        sync.Mutex
	following map[uuid.UUID]*orders
	// sandboxTold is how this Supervisor told that the sandbox of each turn
	// is readied, for the turns that are queued or that it follows.
	sandboxTold map[uuid.UUID]string
}

// orders signal the goroutine that follows a turn.
type orders struct {
	// leave stops following the turn.
	leave context.CancelFunc
	// stop is signaled when the turn is cancelled, and answers when one of
	// its approval requests may have been answered.
	stop, answers chan struct{}
}

// New returns a Driver that runs turns in sandboxes.
func New(config Config, sandboxes Sandboxes, st *store.Store, ev *events.Streams, m *metrics.Metrics) *Driver {
	if config.Sweep == 0 {
		config.Sweep = Sweep
	}
	if config.CancelGrace == 0 {
		config.CancelGrace = CancelGrace
	}
	if config.SurfaceAwake == 0 {
		config.SurfaceAwake = SurfaceAwake
	}
	return &Driver{
		config: config, id: uuid.New(), sandboxes: sandboxes, store: st, events: ev, metrics: m,
		wake: make(chan struct{}, 1), following: map[uuid.UUID]*orders{}, sandboxTold: map[uuid.UUID]string{},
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
	select {
	case d.wake <- struct{}{}:
	default:
		// A pending wake-up covers this one.
	}
}

// MaxAgentDepth returns how many agents a chain of agents may hold below the
// session that a client opened.
func (d *Driver) MaxAgentDepth() int {
	return d.config.MaxAgentDepth
}

// Accept queues the message, A2A's JSON as the client sent it, as the next
// turn of the session, or as the first turn of a new session of the agent if
// sessionID is uuid.Nil, which the sender sent, and tells the session's
// stream of the turn. name is the sender's name, or empty. parent is the
// session whose agent opens the new session, or nil if a client opens it, and
// the sender owns a new session. files are the uploaded files that the
// message is the first to name, which the turn takes. Accept returns the
// errors of store.CreateSession and store.CreateTurn.
func (d *Driver) Accept(ctx context.Context, agentID, sessionID uuid.UUID, message json.RawMessage, parent *store.Session, sender store.Person, name string, files ...uuid.UUID) (store.Turn, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return store.Turn{}, err
	}
	var turn store.Turn
	var queued int
	if sessionID == uuid.Nil {
		_, turn, queued, err = d.store.CreateSession(ctx, agentID, id, message, d.config.MaxQueuedTurns, parent, sender, name, files...)
	} else {
		turn, queued, err = d.store.CreateTurn(ctx, id, sessionID, message, sender, name, d.config.MaxQueuedTurns, files...)
	}
	if errors.Is(err, store.ErrQueueFull) {
		d.metrics.Refused(metrics.QueueFull)
	}
	if err != nil {
		return store.Turn{}, err
	}
	d.metrics.Accepted(queued)
	told := events.SessionTold{Turn: id, Seq: turn.Seq, SenderName: name}
	if !sender.IsZero() {
		told.Sender = &sender
	}
	// The turn runs without it: a client that follows the session misses it.
	if err := d.events.TellSession(ctx, turn.SessionID, told); err != nil {
		slog.ErrorContext(ctx, "tell the session of a turn", "session", turn.SessionID, "turn", id, "error", err)
	}
	d.Wake()
	return turn, nil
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
		d.Ended(ctx, turn)
		return turn, nil
	}
	// If this fails, the next sweep of the turn's follower signals it.
	if err := d.events.AnnounceCancel(ctx, id); err != nil {
		slog.ErrorContext(ctx, "announce the cancellation of a turn", "turn", id, "error", err)
	}
	return turn, nil
}

// EndSession ends the session and deletes its sandbox, whose snapshot is kept
// for SnapshotRetention. It returns the errors of store.EndSession. If the
// sandbox cannot be deleted, the session still ends and the error is
// returned. The deletion is retried when the session is ended again, and at
// every look at the sandboxes.
func (d *Driver) EndSession(ctx context.Context, id uuid.UUID) (store.Session, error) {
	return d.endSession(ctx, id, "")
}

// endSession ends the session for the reason, as EndSession does.
func (d *Driver) endSession(ctx context.Context, id uuid.UUID, reason string) (store.Session, error) {
	session, err := d.store.EndSession(ctx, id, reason)
	if err != nil {
		return session, err
	}
	if session.Sandbox != "" {
		if err := d.discard(ctx, session, true); err != nil {
			return session, err
		}
	}
	return d.store.Session(ctx, id)
}

// DeleteSession deletes a session that has ended, with what is kept of it:
// its turns, what was said in them, and the files that its messages named,
// with their bytes. A sandbox or a snapshot that the session still has is
// deleted first. It returns the errors of store.DeleteSession.
func (d *Driver) DeleteSession(ctx context.Context, id uuid.UUID) error {
	session, err := d.store.Session(ctx, id)
	if err != nil {
		return err
	}
	if session.EndedAt == nil {
		return store.ErrSessionOpen
	}
	// A look at the sandboxes finds the one of an ended session by the
	// session, so the sandbox goes before it.
	if session.Sandbox != "" {
		if err := d.discard(ctx, session, false); err != nil {
			return err
		}
	}
	if session.Snapshot != "" {
		if err := d.sandboxes.DeleteTag(ctx, session.Snapshot); err != nil {
			return fmt.Errorf("delete the snapshot of session %s: %w", id, err)
		}
	}
	return d.store.DeleteSession(ctx, id, func(files []store.SessionFile) error {
		for _, file := range files {
			if err := d.config.Objects.Delete(ctx, fileKey(file.SpaceID, file.ID)); err != nil {
				return fmt.Errorf("delete a file of session %s: %w", id, err)
			}
		}
		return nil
	})
}

// DeleteAgent deletes the agent, which ends its sessions, and deletes their
// sandboxes and snapshots, since they can no longer be forked. It returns the
// errors of store.DeleteAgent. What cannot be deleted is deleted at a later
// look at the sandboxes.
func (d *Driver) DeleteAgent(ctx context.Context, id uuid.UUID) (store.Agent, error) {
	agent, ended, err := d.store.DeleteAgent(ctx, id)
	if err != nil {
		return store.Agent{}, err
	}
	for _, session := range ended {
		if session.Sandbox != "" {
			if err := d.discard(ctx, session, false); err != nil {
				slog.ErrorContext(ctx, "delete sandbox of ended session", "session", session.ID, "sandbox", session.Sandbox, "error", err)
			}
		}
	}
	return agent, nil
}

// discard deletes an ended session's sandbox and removes it from the
// session. If keep is set, the sandbox's snapshot is kept for
// SnapshotRetention first, unless that is zero.
func (d *Driver) discard(ctx context.Context, session store.Session, keep bool) error {
	if keep && d.config.SnapshotRetention > 0 && session.Snapshot == "" {
		if err := d.keep(ctx, session); err != nil {
			return fmt.Errorf("keep the snapshot of session %s: %w", session.ID, err)
		}
	}
	if err := d.sandboxes.Delete(ctx, session.Sandbox, ""); err != nil {
		return fmt.Errorf("delete sandbox of session %s: %w", session.ID, err)
	}
	_, err := d.store.SetSandbox(ctx, session.ID, session.Sandbox, "")
	return err
}

// Run dispatches queued turns and follows them until ctx is done, including
// turns queued while no Supervisor ran. It also takes over turns whose
// Supervisor is gone.
func (d *Driver) Run(ctx context.Context) {
	go d.events.WatchCancels(ctx, func(turnID uuid.UUID) {
		d.tell(turnID, func(told *orders) chan struct{} { return told.stop })
	})
	go d.events.WatchAnswers(ctx, func(turnID uuid.UUID) {
		d.tell(turnID, func(told *orders) chan struct{} { return told.answers })
	})
	// Dispatching waits for sandboxes to wake up, which must not hold up
	// the sweeps that renew the leases of the turns.
	go d.dispatching(ctx)
	sweeping := time.NewTicker(d.config.Sweep)
	defer sweeping.Stop()
	for {
		select {
		case <-sweeping.C:
			d.sweep(ctx)
		case <-ctx.Done():
			return
		}
	}
}

// dispatching dispatches queued turns whenever it is woken, and at least
// every recheck, until ctx is done.
func (d *Driver) dispatching(ctx context.Context) {
	ticker := time.NewTicker(recheck)
	defer ticker.Stop()
	for {
		d.dispatch(ctx)
		select {
		case <-d.wake:
		case <-ticker.C:
		case <-ctx.Done():
			return
		}
	}
}

// dispatch dispatches the queued turns whose sandboxes have a place on a
// worker. The turn of a session whose sandbox is awake has one. Any other
// turn gets one before it leaves the queue, in the order of the queue: once
// a turn finds no worker with room, even after the idle sandboxes were put
// to sleep, the turns behind it that need room wait too.
func (d *Driver) dispatch(ctx context.Context) {
	d.expire(ctx)
	next, err := d.store.NextTurns(ctx, nextTurns)
	if err != nil {
		slog.ErrorContext(ctx, "read queued turns", "error", err)
		return
	}
	d.forgetSandboxTold(next)
	full := false
	for _, turn := range next {
		if turn.SandboxState != store.SandboxAwake {
			if full = full || !d.place(ctx, turn); full {
				continue
			}
		}
		taken, err := d.store.DispatchTurn(ctx, turn.TurnID)
		if err != nil {
			slog.ErrorContext(ctx, "dispatch turn", "turn", turn.TurnID, "error", err)
			continue
		}
		if !taken {
			continue
		}
		d.metrics.Dispatched(turn.Harness, turn.Waited)
		// If following fails here, a sweep takes the turn over.
		d.follow(ctx, turn.TurnID)
	}
}

// place wakes the queued turn's sandbox on a worker, creating it if the
// session has none, and reports whether a worker had room for it. Idle
// sandboxes are put to sleep, the longest idle first, until one has. A
// sandbox that cannot be created, or fails to wake up for another reason
// such as a crash, is left to the turn's follower.
func (d *Driver) place(ctx context.Context, turn store.QueuedTurn) bool {
	id := turn.Sandbox
	// The turn's follower replaces a lost sandbox with a new one.
	state := events.SandboxWaking
	if id == "" || turn.SandboxState == store.SandboxLost {
		state = events.SandboxStarting
	}
	d.ready(ctx, turn.SessionID, turn.TurnID, state)
	if id == "" {
		created, err := d.create(ctx, turn.SessionID, turn.Atespace, turn.Harness, sandbox.Egress{})
		if err != nil {
			slog.WarnContext(ctx, "create sandbox", "session", turn.SessionID, "error", err)
			return true
		}
		id = created
	}
	err := d.wakeUp(ctx, id)
	for errors.Is(err, sandbox.ErrNoWorker) && d.makeRoom(ctx) {
		err = d.wakeUp(ctx, id)
	}
	switch {
	case errors.Is(err, sandbox.ErrNoWorker):
		return false
	case err == nil:
		// The sandbox has its place even if its turn does not leave the
		// queue, as when it is cancelled meanwhile, and can make room then.
		if err := d.store.SetSandboxState(ctx, turn.SessionID, id, store.SandboxAwake); err != nil {
			slog.ErrorContext(ctx, "record sandbox state", "session", turn.SessionID, "sandbox", id, "error", err)
		}
	}
	return true
}

// ready tells the session's clients that its sandbox is readied for the turn
// as state, events.SandboxStarting or events.SandboxWaking, unless this
// Supervisor told so already. A new sandbox that starts for the turn is
// starting until the turn's harness is ready, also as it wakes.
func (d *Driver) ready(ctx context.Context, sessionID, turnID uuid.UUID, state string) {
	d.mu.Lock()
	told := d.sandboxTold[turnID]
	if told == state || told == events.SandboxStarting {
		d.mu.Unlock()
		return
	}
	d.sandboxTold[turnID] = state
	d.mu.Unlock()
	d.tellSandbox(ctx, sessionID, turnID, state)
}

// readied tells the session's clients that its sandbox is no longer readied
// for the turn: events.SandboxReady once the turn's harness is ready, or
// events.SandboxEnded if the turn ended before.
func (d *Driver) readied(ctx context.Context, sessionID, turnID uuid.UUID, state string) {
	d.mu.Lock()
	delete(d.sandboxTold, turnID)
	d.mu.Unlock()
	d.tellSandbox(ctx, sessionID, turnID, state)
}

// forgetSandboxTold forgets what this Supervisor told of the sandboxes of
// turns that left the queue, of which next holds the head, unless it follows
// them.
func (d *Driver) forgetSandboxTold(next []store.QueuedTurn) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for turnID := range d.sandboxTold {
		_, mine := d.following[turnID]
		if !mine && !slices.ContainsFunc(next, func(turn store.QueuedTurn) bool { return turn.TurnID == turnID }) {
			delete(d.sandboxTold, turnID)
		}
	}
}

// tellSandbox tells the session's clients how its sandbox is readied for the
// turn. That only shows, so a failure is only logged.
func (d *Driver) tellSandbox(ctx context.Context, sessionID, turnID uuid.UUID, state string) {
	if err := d.events.TellSandbox(ctx, sessionID, events.SandboxTold{Turn: turnID, State: state}); err != nil {
		slog.ErrorContext(ctx, "tell how a sandbox is readied", "session", sessionID, "turn", turnID, "state", state, "error", err)
	}
}

// wakeUp wakes the sandbox up, and returns the attempt's error, or nil once a
// worker has taken the sandbox or placing has passed. The sandbox goes on
// waking up on the worker.
func (d *Driver) wakeUp(ctx context.Context, id string) error {
	woken := make(chan error, 1)
	go func() { woken <- d.sandboxes.Resume(ctx, id) }()
	deadline := time.NewTimer(placing)
	defer deadline.Stop()
	look := time.NewTicker(booking)
	defer look.Stop()
	for {
		select {
		case err := <-woken:
			return err
		case <-look.C:
			if seen, err := d.sandboxes.Sandbox(ctx, id); err == nil && seen.State != sandbox.Asleep {
				return nil
			}
		case <-deadline.C:
			return nil
		}
	}
}

// makeRoom puts to sleep the sandbox that has been idle the longest, so that
// a turn that needs room gets it, and reports whether it did. The sandbox of
// a turn that waits for a person is idle too: its snapshot can keep the turn.
func (d *Driver) makeRoom(ctx context.Context) bool {
	idle, err := d.store.IdleSandboxes(ctx, 1)
	if err != nil {
		slog.ErrorContext(ctx, "list idle sandboxes", "error", err)
		return false
	}
	if len(idle) == 0 {
		return false
	}
	switch err := d.suspend(ctx, idle[0].SessionID, idle[0].Sandbox); {
	case err == nil:
		slog.InfoContext(ctx, "idle sandbox put to sleep to make room", "session", idle[0].SessionID, "sandbox", idle[0].Sandbox, "idle", idle[0].Idle.String())
		return true
	case !errors.Is(err, sandbox.ErrNotFound):
		slog.ErrorContext(ctx, "put idle sandbox to sleep to make room", "session", idle[0].SessionID, "sandbox", idle[0].Sandbox, "error", err)
	}
	return false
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
		d.Ended(ctx, turn)
	}
}

// lease is how long a turn stays this Supervisor's after it claims the turn.
// Every sweep renews the claim.
func (d *Driver) lease() time.Duration {
	return 3 * d.config.Sweep
}

// lookEvery is the number of sweeps per look at the sandboxes, and at the
// records of the turns that have ended.
const lookEvery = 6

// unrecorded caps the number of turns whose records one look writes.
const unrecorded = 100

// sweep renews the leases of the turns that this Supervisor follows. It also
// recovers from Supervisors that are gone and from missed announcements: it
// takes over dispatched turns that nobody follows, and signals cancellations
// and answers again.
func (d *Driver) sweep(ctx context.Context) {
	if d.sweeps++; d.sweeps%lookEvery == 0 {
		d.look(ctx)
		d.rewrite(ctx)
		d.prune(ctx)
	}
	d.mu.Lock()
	mine := make(map[uuid.UUID]*orders, len(d.following))
	for turnID, told := range d.following {
		mine[turnID] = told
	}
	d.mu.Unlock()
	for turnID, told := range mine {
		still, err := d.events.Follow(ctx, turnID, d.id, d.lease())
		if err != nil {
			slog.ErrorContext(ctx, "renew turn lease", "turn", turnID, "error", err)
		} else if !still {
			// The lease lapsed and another Supervisor took the turn over.
			// Events are recorded once even while both follow it, so leaving
			// is enough.
			slog.WarnContext(ctx, "turn taken over by another supervisor", "turn", turnID)
			told.leave()
		}
	}
	turns, err := d.store.DispatchedTurns(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "read dispatched turns", "error", err)
		return
	}
	for _, turn := range turns {
		d.follow(ctx, turn.ID)
		if turn.Cancelling > 0 {
			d.tell(turn.ID, func(told *orders) chan struct{} { return told.stop })
		}
		if turn.Waiting {
			d.tell(turn.ID, func(told *orders) chan struct{} { return told.answers })
		}
	}
}

// tell signals the channel that what selects, if this Supervisor follows the
// turn.
func (d *Driver) tell(turnID uuid.UUID, what func(*orders) chan struct{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if told, mine := d.following[turnID]; mine {
		poke(what(told))
	}
}

// follow starts following the turn, unless this or another Supervisor
// already does.
func (d *Driver) follow(ctx context.Context, turnID uuid.UUID) {
	d.mu.Lock()
	_, mine := d.following[turnID]
	d.mu.Unlock()
	if mine {
		return
	}
	mine, err := d.events.Follow(ctx, turnID, d.id, d.lease())
	if err != nil {
		slog.ErrorContext(ctx, "claim turn lease", "turn", turnID, "error", err)
		return
	}
	if !mine {
		return
	}
	following, leave := context.WithCancel(ctx)
	told := &orders{leave: leave, stop: make(chan struct{}, 1), answers: make(chan struct{}, 1)}
	d.mu.Lock()
	d.following[turnID] = told
	d.mu.Unlock()
	go func() {
		defer func() {
			leave()
			d.mu.Lock()
			delete(d.following, turnID)
			d.mu.Unlock()
			// Release the lease even if ctx is done, so that another
			// Supervisor can take the turn over at once.
			leaving, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer done()
			if err := d.events.Leave(leaving, turnID, d.id); err != nil {
				slog.ErrorContext(ctx, "release turn lease", "turn", turnID, "error", err)
			}
		}()
		d.run(following, turnID, told)
	}()
}

// end ends the turn and reports whether it has ended, by this call or an
// earlier one.
func (d *Driver) end(ctx context.Context, turnID uuid.UUID, succeeded bool, failure store.Failure) bool {
	turn, changed, err := d.store.EndTurn(ctx, turnID, succeeded, failure)
	if err != nil {
		slog.ErrorContext(ctx, "end turn", "turn", turnID, "error", err)
		return false
	}
	if changed {
		d.Ended(ctx, turn)
		// The session's sandbox can make room for a queued turn now.
		d.Wake()
	}
	return true
}

// Ended publishes the last event of a turn that has ended, writes the turn's
// record to the store, records the turn in the metrics, and has the driver
// dispatch soon, for the session's next turn.
func (d *Driver) Ended(ctx context.Context, turn store.Turn) {
	slog.InfoContext(ctx, "turn ended", "turn", turn.ID, "state", turn.State)
	// The next turn of the session, if one is queued, may leave the queue.
	d.Wake()
	if turn.StartedAt == nil {
		d.readied(ctx, turn.SessionID, turn.ID, events.SandboxEnded)
	}
	// If this fails, clients learn how the turn ended from its record.
	if err := d.events.AppendLast(ctx, turn, d.cancellerOf(ctx, turn)); err != nil {
		slog.ErrorContext(ctx, "publish turn event", "turn", turn.ID, "error", err)
	}
	// If this fails, a later sweep writes the record.
	if err := d.write(ctx, turn.ID, turn.StartedAt != nil); err != nil {
		slog.ErrorContext(ctx, "write the record of a turn", "turn", turn.ID, "error", err)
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

// write writes the record of the ended turn to the store from the turn's
// events, and then lets the event log forget the turn. started reports
// whether the turn's harness had the message: if the log no longer has
// anything from the turn's runner, the record is incomplete.
func (d *Driver) write(ctx context.Context, turnID uuid.UUID, started bool) error {
	record, _, err := d.events.Record(ctx, turnID)
	if err != nil {
		return err
	}
	items, err := record.Items()
	if err != nil {
		return err
	}
	received, err := d.events.Received(ctx, turnID)
	if err != nil {
		return err
	}
	if _, err := d.store.RecordTurn(ctx, turnID, items, started && received == 0); err != nil {
		return err
	}
	return d.events.Retire(ctx, turnID)
}

// rewrite writes the records of the turns that ended over a lease ago and
// whose records are not written, as when the store was unreachable when they
// ended or their Supervisor stopped.
func (d *Driver) rewrite(ctx context.Context) {
	turns, err := d.store.UnrecordedTurns(ctx, time.Now().Add(-d.lease()), unrecorded)
	if err != nil {
		slog.ErrorContext(ctx, "list unrecorded turns", "error", err)
		return
	}
	for _, turn := range turns {
		if err := d.write(ctx, turn.ID, turn.Started); err != nil {
			slog.ErrorContext(ctx, "write the record of a turn", "turn", turn.ID, "error", err)
		}
	}
}

// poke signals told without blocking. A pending signal covers this one.
func poke(told chan struct{}) {
	select {
	case told <- struct{}{}:
	default:
	}
}
