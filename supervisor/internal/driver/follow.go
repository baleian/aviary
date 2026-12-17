package driver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/objects"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

// run is the state of a turn that this Supervisor follows.
type run struct {
	turn       store.FollowedTurn
	follower   *follower
	dispatched time.Time
	// changed is signaled when the deadline moves, and asked when the turn
	// is cancelled. roused is signaled when an answer or a cancellation may
	// have come for a turn that waits for a person.
	changed, asked, roused chan struct{}

	mu      sync.Mutex
	sandbox string
	runner  *sandbox.Runner
	// started is set once the harness is ready for the message.
	started bool
	// stopping is when the turn was cancelled, or zero.
	stopping time.Time
	// holdup is why the turn has not reached its runner yet.
	holdup string
	// woken is set once the session records that its sandbox is awake.
	woken bool
	// givenUp is why the turn was given up, if it was.
	givenUp *store.Failure
	// gone is set once the session's sandbox is found gone.
	gone bool
	// surface is when a call began to wait on a surface, if one waits, so
	// that the sandbox sleeps soon after.
	surface time.Time
}

// SurfaceAwake is how long the sandbox of a turn stays awake while a call
// waits on a surface, before it sleeps. A harness may time out a tool call
// that waits while it is awake for a minute or less, and the time asleep
// does not count.
const SurfaceAwake = 10 * time.Second

// waitOnSurface records that a call began to wait on a surface at the time,
// or with zero, that none waits.
func (r *run) waitOnSurface(at time.Time) {
	r.mu.Lock()
	r.surface = at
	r.mu.Unlock()
	poke(r.changed)
}

// surfaceWait returns when a call began to wait on a surface, or zero if
// none waits.
func (r *run) surfaceWait() time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.surface
}

// again is the interval between attempts to reach the runner.
func (d *Driver) again() time.Duration {
	return d.config.Sweep / 10
}

// run follows the turn: it gets the session's sandbox running, gives the
// turn to its runner and records the runner's events until the turn ends.
// If ctx is done or the turn is left before that, the next Supervisor to
// follow the turn continues from what was recorded.
func (d *Driver) run(ctx context.Context, f *follower) {
	turnID := f.turnID
	turn, err := d.takeTurn(ctx, f)
	switch {
	case errors.Is(err, store.ErrTurnEnded), errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrChanged):
		return
	case err != nil:
		slog.ErrorContext(ctx, "read turn to follow", "turn", turnID, "error", err)
		return
	}
	received, err := d.events.Received(ctx, turnID)
	if err != nil {
		slog.ErrorContext(ctx, "read last received event", "turn", turnID, "error", err)
		return
	}
	slog.InfoContext(ctx, "following turn", "turn", turnID, "received", received)
	defer d.metrics.Following(turn.Harness)()

	r := &run{
		turn: turn, follower: f, dispatched: time.Now().Add(-turn.Dispatched),
		changed: make(chan struct{}, 1), asked: make(chan struct{}, 1), roused: make(chan struct{}, 1),
		sandbox: turn.Sandbox, started: turn.StartedAt != nil,
	}
	if turn.CancelRequestedAt != nil {
		r.stopping = *turn.CancelRequestedAt
	}
	// following is cancelled when the turn is given up. Ending the turn uses
	// ctx, so that it still happens then.
	following, leave := context.WithCancel(ctx)
	defer leave()
	// A call that waited on a surface when another Supervisor followed the
	// turn waits from now.
	if turn.State == store.TurnRunning {
		if asked, err := d.requests(ctx, r); err == nil && waitsOnSurface(asked) {
			r.surface = time.Now()
		}
	}
	go d.watch(following, leave, r)

	if runner := d.reach(ctx, following, r); runner != nil {
		if outcome := d.read(ctx, following, r, runner, received); outcome != nil {
			leave()
			d.end(ctx, r, *outcome)
			return
		}
	}
	if failure := r.failure(); failure != nil {
		d.giveUp(ctx, r, *failure)
	}
}

// watch passes cancellations and answers on to the runner, puts the sandbox
// to sleep soon after a call begins to wait on a surface, and gives the turn
// up when it passes its deadline.
func (d *Driver) watch(following context.Context, leave context.CancelFunc, r *run) {
	for {
		at, _ := d.limit(following, r)
		sleeps := r.surfaceWait()
		if !sleeps.IsZero() {
			sleeps = sleeps.Add(d.config.SurfaceAwake)
			if sleeps.Before(at) {
				at = sleeps
			}
		}
		timer := time.NewTimer(time.Until(at))
		select {
		case <-following.Done():
			timer.Stop()
			return
		case <-timer.C:
			if !sleeps.IsZero() && !time.Now().Before(sleeps) {
				d.sleepWhileWaiting(following, r)
				continue
			}
			// The deadline may have moved since the timer was set.
			if at, failure := d.limit(following, r); !time.Now().Before(at) {
				r.giveUp(failure)
				leave()
				return
			}
		case <-r.changed:
		case <-r.follower.stop:
			// If this fails, the next sweep signals stop again.
			if runner := r.stop(); runner != nil {
				err := runner.Cancel(following, r.turn.ID)
				if err != nil && !errors.Is(err, sandbox.ErrNotFound) {
					slog.WarnContext(following, "cancel turn on runner", "turn", r.turn.ID, "error", err)
				}
			}
			poke(r.roused)
		case <-r.follower.answers:
			d.answer(following, r)
		}
		timer.Stop()
	}
}

// sleepWhileWaiting puts the sandbox of the turn to sleep while a call waits
// on a surface for a person's answer, unless the answer has come or the turn
// is cancelled.
func (d *Driver) sleepWhileWaiting(ctx context.Context, r *run) {
	r.waitOnSurface(time.Time{})
	asked, err := d.requests(ctx, r)
	if err != nil {
		slog.ErrorContext(ctx, "read the requests of a turn", "turn", r.turn.ID, "error", err)
		return
	}
	id := r.sandboxID()
	if r.stopped() || id == "" || !waitsOnSurface(asked) || !unanswered(asked) {
		return
	}
	switch err := d.suspend(ctx, r.turn.SessionID, id); {
	case err == nil:
		slog.InfoContext(ctx, "sandbox put to sleep while its turn waits on a surface", "turn", r.turn.ID, "sandbox", id)
	case !errors.Is(err, sandbox.ErrNotFound):
		slog.WarnContext(ctx, "put the sandbox of a waiting turn to sleep", "turn", r.turn.ID, "sandbox", id, "error", err)
	}
}

// waitsOnSurface reports whether a call waits on a surface without an
// answer.
func waitsOnSurface(asked []events.Asked) bool {
	for _, request := range asked {
		if request.Surface != "" && !request.Resolved && !request.Answered() {
			return true
		}
	}
	return false
}

// requests returns the requests of the turn's harness for a person, as the
// turn's events tell them. Once none of them waits for a person's answer,
// the turn's wait is over.
func (d *Driver) requests(ctx context.Context, r *run) ([]events.Asked, error) {
	wait, err := d.store.Waiting(ctx, r.turn.ID)
	if err != nil {
		return nil, err
	}
	record, _, err := d.events.Record(ctx, r.turn.ID)
	if err != nil {
		return nil, err
	}
	asked := record.Asked()
	if wait.Active && len(asked) > 0 && !unanswered(asked) {
		// Another request may already be waiting in the store but not
		// yet visible in the log.
		lasted, waited, err := d.store.EndWaiting(ctx, wait, asked[len(asked)-1].ID)
		if err != nil {
			return nil, err
		}
		if waited {
			d.metrics.Approved(r.turn.Harness, outcome(asked), lasted)
			// The time that the turn waited does not count toward its
			// deadline.
			poke(r.changed)
		}
	}
	return asked, nil
}

// unanswered reports whether one of the requests waits for a person's
// answer.
func unanswered(asked []events.Asked) bool {
	for _, request := range asked {
		if !request.Resolved && !request.Answered() {
			return true
		}
	}
	return false
}

// outcome returns how the wait for the requests' answers ended: with the
// kind of the option chosen for the last approval request that has an
// answer, as answered if that is an answer on a surface, or as cancelled if
// none has an answer.
func outcome(asked []events.Asked) string {
	for i := len(asked) - 1; i >= 0; i-- {
		switch {
		case asked[i].Reply != nil:
			return "answered"
		case asked[i].Answer == "":
			continue
		}
		var request struct {
			Options []struct{ ID, Kind string } `json:"options"`
		}
		// The request comes from the sandbox.
		_ = json.Unmarshal(asked[i].Request, &request)
		for _, option := range request.Options {
			if option.ID == asked[i].Answer {
				return option.Kind
			}
		}
		return ""
	}
	return "cancelled"
}

// answer passes the answers that the harness has not received yet on to the
// runner. Repeating an answer is harmless: the runner ignores answers that no
// request waits for.
func (d *Driver) answer(ctx context.Context, r *run) {
	runner := r.reached()
	if runner == nil {
		return
	}
	asked, err := d.requests(ctx, r)
	if err != nil {
		slog.ErrorContext(ctx, "read the approval requests of a turn", "turn", r.turn.ID, "error", err)
		return
	}
	for _, request := range asked {
		if request.Resolved || !request.Answered() {
			continue
		}
		var err error
		if request.Reply != nil {
			err = runner.AnswerSurface(ctx, r.turn.ID, request.ID, request.Reply)
		} else {
			err = runner.Answer(ctx, r.turn.ID, request.ID, request.Answer)
		}
		if err != nil && !errors.Is(err, sandbox.ErrNotFound) {
			slog.WarnContext(ctx, "send answer to runner", "turn", r.turn.ID, "request", request.ID, "error", err)
		}
	}
	poke(r.roused)
}

// reach gets the session's sandbox running and gives the turn to its runner,
// unless the turn was given before. It returns the runner, or nil if the
// turn is not to be followed further.
func (d *Driver) reach(ctx, following context.Context, r *run) *sandbox.Runner {
	for following.Err() == nil {
		// A turn that is cancelled before its runner has it never runs.
		if r.turn.State == store.TurnDispatching {
			if r.stopped() {
				d.end(ctx, r, store.Outcome{})
				return nil
			}
			if at, failure := r.limit(d.config, 0); !time.Now().Before(at) {
				r.giveUp(failure)
				return nil
			}
		}
		runner, err := d.attempt(ctx, following, r)
		if runner != nil {
			r.reach(runner)
			return runner
		}
		if err == nil {
			return nil
		}
		r.hold(err.Error())
		select {
		case <-time.After(d.again()):
		case <-r.asked:
		case <-following.Done():
		}
	}
	return nil
}

// attempt returns a runner, an error to retry, or neither to stop following.
func (d *Driver) attempt(ctx, following context.Context, r *run) (*sandbox.Runner, error) {
	turn := r.turn
	running := turn.State == store.TurnRunning
	id := r.sandboxID()
	if id == "" && running {
		r.lose()
		return nil, nil
	}
	var pieces []piece
	var set setup
	if !running {
		var kept bool
		var err error
		pieces, kept, err = d.plan(following, turn.Message)
		switch {
		case errors.Is(err, objects.ErrNotFound):
			r.giveUp(store.Failure{Reason: store.FailureMessageLost, Message: "a file that the turn's message names is gone: send it again"})
			return nil, nil
		case err != nil:
			return nil, err
		case !kept:
			r.giveUp(store.Failure{Reason: store.FailureMessageLost, Message: "the turn's message is not kept: send it again"})
			return nil, nil
		}
		if set, err = d.setUp(following, turn); err != nil {
			if errors.Is(err, errHostNotAllowed) {
				r.giveUp(store.Failure{Reason: store.FailureHostNotAllowed, Message: err.Error()})
				return nil, nil
			}
			return nil, err
		}
	}
	if id == "" {
		var err error
		if id, err = d.provide(ctx, r, set.egress); err != nil {
			return nil, fmt.Errorf("create sandbox: %w", err)
		}
	}
	seen, err := d.sandboxes.Sandbox(following, id)
	switch {
	case errors.Is(err, sandbox.ErrNotFound), err == nil && seen.State == sandbox.Lost:
		if running {
			r.lose()
			return nil, nil
		}
		// The sandbox was lost after the session's last turn, or was never
		// created.
		gone := "the session's sandbox is gone"
		if err == nil {
			gone = "the session's sandbox is lost: " + seen.Message
		}
		slog.WarnContext(ctx, gone, "session", turn.SessionID, "sandbox", id)
		expired, err := d.expired(following, turn)
		if err != nil {
			return nil, fmt.Errorf("check session retention: %w", err)
		}
		d.forget(ctx, turn.SessionID, id)
		r.keep("")
		if expired {
			r.giveUp(store.Failure{
				Reason:  store.FailureSessionExpired,
				Message: fmt.Sprintf("the session's previous message is older than %s and its sandbox is gone: the session has ended", d.config.Retention),
			})
			return nil, nil
		}
		// The next attempt creates a new one.
		return nil, errors.New(gone + "; creating a new one")
	case err != nil:
		return nil, fmt.Errorf("get sandbox: %w", err)
	case seen.State == sandbox.Crashed:
		// A turn that the sandbox had is lost with what it did. Giving the
		// turn up reverts the sandbox.
		if running {
			r.giveUp(store.Failure{Reason: store.FailureSandboxLost, Message: "the session's sandbox crashed: " + seen.Message})
			return nil, nil
		}
		// Reverted to its last snapshot, the sandbox sleeps, and the next
		// attempt wakes it.
		if err := d.sandboxes.Revert(following, id); err != nil {
			return nil, fmt.Errorf("revert the crashed sandbox: %w", err)
		}
		return nil, errors.New("the session's sandbox crashed, and was reverted to its last snapshot")
	case seen.State == sandbox.Asleep:
		// A turn that its runner had goes on if the snapshot kept it, and is
		// reported lost by the runner otherwise.
		if !running {
			d.ready(ctx, turn.SessionID, turn.ID, events.SandboxWaking)
		}
		switch err := d.sandboxes.Resume(following, id); {
		case errors.Is(err, sandbox.ErrNoWorker):
			// The sandbox lost its place after its turn was dispatched, for
			// example to another turn that made room. The next attempt tries
			// again.
			d.makeRoom(following)
			return nil, errors.New("no worker has room for the session's sandbox yet")
		case errors.Is(err, sandbox.ErrCrashed):
			return nil, errors.New("the session's sandbox crashed while it woke up")
		case err != nil:
			return nil, fmt.Errorf("wake sandbox: %w", err)
		}
		d.awaken(ctx, r, id)
	case seen.State != sandbox.Running:
		why := "the session's sandbox is not running yet"
		if seen.Message != "" {
			why += ": " + seen.Message
		}
		return nil, errors.New(why)
	}
	runner := d.sandboxes.Runner(id)
	if running {
		return runner, nil
	}
	// The sandbox runs although the session does not record it as awake, as
	// when the dispatcher woke it up.
	if turn.SandboxState != store.SandboxAwake {
		d.awaken(ctx, r, id)
	}
	// The agent's provider or the servers of its space may have changed
	// since the last turn.
	if err := d.sandboxes.SetEgress(following, id, set.egress); err != nil {
		return nil, fmt.Errorf("set the egress of the sandbox: %w", err)
	}
	prompt, err := d.give(following, runner, turn.Seq, pieces)
	switch {
	case errors.Is(err, objects.ErrNotFound):
		r.giveUp(store.Failure{Reason: store.FailureMessageLost, Message: "a file that the turn's message names is gone: send it again"})
		return nil, nil
	case errors.Is(err, sandbox.ErrNoRoom):
		r.giveUp(store.Failure{Reason: store.FailureRunner, Message: "the sandbox has no room for a file that the turn's message names"})
		return nil, nil
	case err != nil:
		return nil, fmt.Errorf("write the files of the turn's message: %w", err)
	}
	if err := d.authorizeStart(following, r); err != nil {
		// A lost commit reply leaves the next follower to read the decision.
		if !errors.Is(err, store.ErrChanged) && following.Err() == nil {
			slog.ErrorContext(ctx, "authorize runner start", "turn", turn.ID, "error", err)
		}
		return nil, nil
	}
	err = runner.Start(following, turn.ID, sandbox.Turn{
		Prompt: prompt, Instructions: turn.Instructions, Environment: set.environment, McpServers: set.servers,
		BatchMilliseconds: d.config.Batch.Milliseconds(), ResourcesMilliseconds: reporting.Milliseconds(),
		Surfaces: set.surfaces, Action: actionOf(turn.Message),
	})
	if errors.Is(err, sandbox.ErrBusy) {
		// The runner still runs an earlier turn that the store records as
		// ended, such as one that a snapshot kept. The runner stops it, and a
		// later attempt gives this turn.
		next, err := d.store.RunnerRefusedTurn(following, r.follower.id, r.turn.Checkpoint)
		if err != nil {
			if !errors.Is(err, store.ErrChanged) && following.Err() == nil {
				slog.ErrorContext(ctx, "record runner refusal", "turn", turn.ID, "error", err)
			}
			return nil, nil
		}
		r.turn.State, r.turn.Checkpoint = store.TurnDispatching, next
		return nil, errors.New("the session's runner is stopping an earlier turn")
	}
	if err != nil {
		// A lost reply cannot distinguish a missed Start from a lost runner.
		// Read this turn by ID, just as a new follower would.
		slog.WarnContext(ctx, "start turn unconfirmed", "turn", turn.ID, "error", err)
	}
	return runner, nil
}

// Preparation can outlast a lease. Confirm it before committing the only
// transition that allows Start, even if the runner has sent no events yet.
func (d *Driver) authorizeStart(ctx context.Context, r *run) error {
	if err := d.checkLease(ctx, r.follower); err != nil {
		return err
	}
	limit := d.config.MaxTurn
	if d.config.MaxStartup > 0 {
		limit = min(limit, d.config.MaxStartup)
	}
	next, err := d.store.AuthorizeTurnStart(ctx, r.follower.id, r.turn.Checkpoint, limit)
	if err != nil {
		return err
	}
	r.turn.State, r.turn.Checkpoint = store.TurnRunning, next
	return nil
}

// A missing sandbox expired only if the session was already past Retention
// when the message arrived. Time in the queue does not count.
func (d *Driver) expired(ctx context.Context, turn store.FollowedTurn) (bool, error) {
	if d.config.Retention == 0 {
		return false, nil
	}
	return d.store.SessionInactiveBefore(ctx, turn.SessionID, turn.Seq, turn.CreatedAt.Add(-d.config.Retention))
}

// awaken records that the session's sandbox is awake, once for the turn.
func (d *Driver) awaken(ctx context.Context, r *run, id string) {
	if !r.wake() {
		return
	}
	if err := d.store.SetSandboxState(ctx, r.turn.SessionID, id, store.SandboxAwake); err != nil {
		slog.ErrorContext(ctx, "record sandbox state", "session", r.turn.SessionID, "sandbox", id, "error", err)
	}
}

// provide creates the session's sandbox, which may reach what egress
// allows, and returns its name.
func (d *Driver) provide(ctx context.Context, r *run, egress sandbox.Egress) (string, error) {
	d.ready(ctx, r.turn.SessionID, r.turn.ID, events.SandboxStarting)
	name, err := d.create(ctx, r.turn.SessionID, r.turn.Atespace, r.turn.Harness, egress)
	if err != nil {
		return "", err
	}
	r.keep(name)
	return name, nil
}

// create creates the session's sandbox for the harness in the atespace,
// which may reach what egress allows, records it as the session's, and
// returns its ID.
func (d *Driver) create(ctx context.Context, sessionID uuid.UUID, atespace, harness string, egress sandbox.Egress) (string, error) {
	if !d.HasHarness(harness) {
		return "", fmt.Errorf("harness %s is not configured", harness)
	}
	err := d.sandboxes.Create(ctx, sandbox.Request{Session: sessionID, Atespace: atespace, Harness: harness, Egress: egress})
	if err != nil {
		return "", err
	}
	// The ID derives from the session, so Supervisors that create the
	// sandbox at the same time create the same one.
	name := sandbox.ID(atespace, sessionID)
	if _, err := d.store.SetSandbox(ctx, sessionID, "", name); err != nil {
		return "", err
	}
	slog.InfoContext(ctx, "sandbox created", "session", sessionID, "sandbox", name)
	return name, nil
}

// forget deletes the sandbox and removes it from the session.
func (d *Driver) forget(ctx context.Context, sessionID uuid.UUID, id string) {
	if err := d.sandboxes.Delete(ctx, id, ""); err != nil {
		slog.ErrorContext(ctx, "delete sandbox", "session", sessionID, "sandbox", id, "error", err)
	}
	if _, err := d.store.SetSandbox(ctx, sessionID, id, ""); err != nil {
		slog.ErrorContext(ctx, "clear session sandbox", "session", sessionID, "sandbox", id, "error", err)
	}
}

// giveUp ends the turn as failed. If the runner may have the turn, the
// sandbox is stopped, which stops the turn, and the session's next turn
// wakes it. A sandbox that is gone is recorded as lost, and the next turn
// creates a new one. A sandbox that the turn has not reached, such as one
// still being created or woken, is left alone.
func (d *Driver) giveUp(ctx context.Context, r *run, failure store.Failure) {
	slog.WarnContext(ctx, "giving up turn", "turn", r.turn.ID, "reason", failure.Reason, "message", failure.Message)
	if id := r.sandboxID(); id != "" && r.turn.State == store.TurnRunning {
		// A late timeout must not revert the new follower's sandbox.
		if err := d.checkLease(ctx, r.follower); err != nil {
			slog.WarnContext(ctx, "check lease before stopping sandbox", "turn", r.turn.ID, "error", err)
			return
		}
		var err error
		gone := r.lost()
		if !gone {
			err = d.halt(ctx, r.turn.SessionID, id)
			gone = errors.Is(err, sandbox.ErrNotFound)
		}
		if gone {
			err = d.store.SetSandboxState(ctx, r.turn.SessionID, id, store.SandboxLost)
		}
		// Leave the turn unended; a later sweep follows it again and retries.
		if err != nil {
			slog.ErrorContext(ctx, "give up turn", "turn", r.turn.ID, "sandbox", id, "error", err)
			return
		}
	}
	if d.end(ctx, r, store.Outcome{Failure: failure}) && failure.Reason == store.FailureSessionExpired {
		d.expireSession(ctx, r.turn.SessionID, r.turn.CreatedAt)
	}
}

// read records the runner's events and returns the outcome, if known.
// If the log loses events, the runner can replay them from the first.
func (d *Driver) read(ctx, following context.Context, r *run, runner *sandbox.Runner, after uint64) *store.Outcome {
	turn := r.turn
	// rewinding is set once the log lacks events of the turn, until the
	// runner sends the first again. What the log has left of the turn is
	// deleted only then, since a runner that has lost the turn sends none.
	rewinding := false
	for following.Err() == nil {
		var ended *store.Outcome
		record := func(event sandbox.Event) error {
			if rewinding {
				if err := d.events.Rewind(following, turn.ID); err != nil {
					return err
				}
				rewinding = false
			}
			outcome, err := d.record(following, r, event)
			if err != nil {
				return err
			}
			if outcome != nil {
				// Only EndTurn commits the outcome. Check for a gap without
				// advancing the cursor past an event the next Supervisor may
				// still need if that commit fails.
				received, err := d.events.Received(following, turn.ID)
				if err != nil {
					return err
				}
				if received < event.Seq-1 {
					return events.ErrGap
				}
				ended = outcome
				return errEnded
			}
			after = event.Seq
			return nil
		}
		from := after
		err := runner.Events(following, turn.ID, from, record)
		if err == nil && after == from && after > 0 {
			// An older Supervisor could advance past the last event before
			// committing the outcome. Only an empty stream on resume needs
			// this check.
			err = runner.Events(following, turn.ID, after-1, func(event sandbox.Event) error {
				if event.Seq == after && event.Name != "finished" && event.Name != "failed" {
					return nil
				}
				return record(event)
			})
		}
		switch {
		case ended != nil:
			return ended
		case following.Err() != nil:
			return nil
		case errors.Is(err, sandbox.ErrNotFound):
			return &store.Outcome{Failure: store.Failure{
				Reason: store.FailureRunner, Message: "the session's runner no longer has the turn",
			}}
		case errors.Is(err, sandbox.ErrEventTooLarge):
			r.giveUp(store.Failure{Reason: store.FailureRunner, Message: err.Error()})
			return nil
		case errors.Is(err, events.ErrGap):
			// Only the Supervisor that holds the lease records the turn
			// again, so that two of them do not undo each other's work.
			switch err := d.checkLease(following, r.follower); {
			case errors.Is(err, store.ErrChanged):
				slog.WarnContext(ctx, "turn taken over by another supervisor", "turn", turn.ID)
				return nil
			case err != nil:
				slog.WarnContext(ctx, "check turn lease", "turn", turn.ID, "error", err)
			default:
				slog.WarnContext(ctx, "the event log lost events of the turn", "turn", turn.ID, "recorded", after)
				after, rewinding = 0, true
			}
		case err != nil:
			slog.WarnContext(ctx, "read turn events", "turn", turn.ID, "after", after, "error", err)
		}
		// The stream was cut off, the runner cannot be reached, or the turn's
		// events are read again.
		id := r.sandboxID()
		seen, gone := d.sandboxes.Sandbox(following, id)
		switch {
		case errors.Is(gone, sandbox.ErrNotFound), gone == nil && seen.State == sandbox.Lost:
			r.lose()
			return nil
		case gone == nil && seen.State == sandbox.Crashed:
			// Giving the turn up reverts the sandbox.
			r.giveUp(store.Failure{Reason: store.FailureSandboxLost, Message: "the session's sandbox crashed: " + seen.Message})
			return nil
		case gone == nil && seen.State == sandbox.Asleep:
			d.rouse(following, r, id)
		}
		select {
		case <-time.After(d.again()):
		case <-following.Done():
		}
		// Another Supervisor may have recorded more of the turn.
		if recorded, err := d.events.Received(following, turn.ID); err == nil && recorded > after && !rewinding {
			after = recorded
		}
	}
	return nil
}

// rouse wakes the sandbox of a running turn that went to sleep, as while the
// turn waited for a person or when its worker went away. If the snapshot kept
// the turn, the turn goes on; otherwise the runner reports it lost. While the
// turn still waits for a person, the sandbox is not woken to read its events:
// it sleeps on until an answer or a cancellation comes.
func (d *Driver) rouse(ctx context.Context, r *run, id string) {
	for d.waits(ctx, r) {
		select {
		case <-r.roused:
		case <-time.After(d.config.Sweep):
		case <-ctx.Done():
			return
		}
	}
	switch err := d.sandboxes.Resume(ctx, id); {
	case errors.Is(err, sandbox.ErrNoWorker):
		d.makeRoom(ctx)
	case err != nil:
		slog.WarnContext(ctx, "wake the sandbox of a running turn", "turn", r.turn.ID, "sandbox", id, "error", err)
	default:
		if err := d.store.SetSandboxState(ctx, r.turn.SessionID, id, store.SandboxAwake); err != nil {
			slog.ErrorContext(ctx, "record sandbox state", "session", r.turn.SessionID, "sandbox", id, "error", err)
		}
		// An answer that came while the sandbox slept may not have reached
		// the runner.
		poke(r.follower.answers)
	}
}

// waits reports whether the turn waits for a person, so that its sandbox may
// sleep meanwhile: while one of its approval requests waits for an answer,
// and the turn is not cancelled.
func (d *Driver) waits(ctx context.Context, r *run) bool {
	if r.stopped() {
		return false
	}
	asked, err := d.requests(ctx, r)
	if err != nil {
		slog.ErrorContext(ctx, "read the approval requests of a turn", "turn", r.turn.ID, "error", err)
		return false
	}
	return unanswered(asked)
}

// errEnded stops reading the events of a turn that has ended.
var errEnded = errors.New("the turn has ended")

// passed are the runner events that are passed on to clients. Since the
// sandbox is not trusted, no other event of the runner is.
var passed = map[string]bool{
	"message.delta":      true,
	"thought.delta":      true,
	"tool.call":          true,
	"tool.update":        true,
	"plan.update":        true,
	"session.update":     true,
	"mcp.unsupported":    true,
	"approval.requested": true,
	"approval.resolved":  true,
	"surface.update":     true,
	"surface.waiting":    true,
	"surface.answered":   true,
	"surface.cancelled":  true,
}

// record records an event of the turn's runner. The event may have been
// recorded already, by this or another Supervisor. record returns how the
// turn ended, if the event ends it.
func (d *Driver) record(ctx context.Context, r *run, event sandbox.Event) (*store.Outcome, error) {
	turn := r.turn
	wrong := &store.Outcome{Failure: store.Failure{
		Reason: store.FailureRunner, Message: fmt.Sprintf("the runner sent an invalid %q event", event.Name),
	}}
	data := event.Data
	switch event.Name {
	case "started":
		// The runner tells the turn that it ran before, which is as far as
		// the harness remembers the session.
		var told struct {
			Before *struct {
				Turn    uuid.UUID `json:"turn"`
				Left    bool      `json:"left"`
				Waiting string    `json:"waiting"`
			} `json:"before"`
		}
		if json.Unmarshal(data, &told) != nil {
			return wrong, nil
		}
		var remembered *store.Remembered
		if before := told.Before; before != nil {
			remembered = &store.Remembered{Turn: before.Turn, Left: before.Left, Waiting: before.Waiting}
		}
		startup, first, err := d.store.StartTurn(ctx, turn.ID, r.follower.id, remembered)
		if err != nil {
			return nil, err
		}
		if first {
			d.metrics.Started(turn.Harness, startup)
			d.readied(ctx, turn.SessionID, turn.ID, events.SandboxReady)
		}
		r.start()
		return nil, d.events.Receive(ctx, turn.ID, event.Seq, events.TurnStarted, struct{}{})
	case "finished":
		var told struct {
			StopReason string       `json:"stop_reason"`
			Usage      *store.Usage `json:"usage"`
			// The context, where the harness told none in the turn.
			Context json.RawMessage `json:"context"`
		}
		if json.Unmarshal(data, &told) != nil || told.StopReason == "" {
			return wrong, nil
		}
		if told.Context != nil {
			if err := d.tellContext(ctx, turn, told.Context); err != nil {
				return nil, err
			}
		}
		return &store.Outcome{StopReason: told.StopReason, Usage: told.Usage}, nil
	case "failed":
		var failure store.Failure
		if json.Unmarshal(data, &failure) != nil {
			return wrong, nil
		}
		switch failure.Reason {
		case store.FailureHarness, store.FailureResume, store.FailureRunner:
		default:
			failure.Reason = store.FailureRunner
		}
		return &store.Outcome{Failure: failure}, nil
	case "context.update":
		if err := d.tellContext(ctx, turn, data); err != nil {
			return nil, err
		}
	case "resources.update":
		if err := d.tellResources(ctx, turn, data); err != nil {
			return nil, err
		}
	case "approval.requested", "approval.resolved", "surface.waiting", "surface.answered", "surface.cancelled":
		var asked struct {
			ID      string  `json:"id"`
			Request *string `json:"request"`
		}
		surface := strings.HasPrefix(event.Name, "surface.")
		if json.Unmarshal(data, &asked) != nil || asked.ID == "" || surface && (asked.Request == nil || *asked.Request == "") {
			return wrong, nil
		}
		if event.Name == "approval.requested" || event.Name == "surface.waiting" {
			request := asked.ID
			if surface {
				request = *asked.Request
			}
			// Recorded before the event is passed on, so that the sandbox
			// of a turn that a client sees waiting may sleep.
			waiting, err := d.beginWaiting(ctx, turn.ID, event.Seq, request)
			if err != nil {
				return nil, err
			}
			if surface && waiting {
				r.waitOnSurface(time.Now())
			}
			break
		}
		if err := d.events.Receive(ctx, turn.ID, event.Seq, event.Name, data); err != nil {
			return nil, err
		}
		if surface {
			r.waitOnSurface(time.Time{})
		}
		// Only the runner's confirmations survive losing the log.
		requests, err := d.requests(ctx, r)
		if err != nil || len(requests) == 0 {
			return nil, err
		}
		for _, request := range requests {
			if !request.Resolved {
				return nil, nil
			}
		}
		return nil, d.store.ConfirmWaiting(ctx, turn.ID, event.Seq)
	}
	if !passed[event.Name] {
		return nil, d.events.Receive(ctx, turn.ID, event.Seq, "", nil)
	}
	return nil, d.events.Receive(ctx, turn.ID, event.Seq, event.Name, data)
}

// beginWaiting distinguishes a late copy from a replay after log loss.
// Only the next message missing from the log can restore the latest wait.
// Receive handles any gap before that message.
func (d *Driver) beginWaiting(ctx context.Context, turnID uuid.UUID, seq uint64, request string) (bool, error) {
	if began, err := d.store.BeginWaiting(ctx, turnID, seq, request); err != nil || began {
		return began, err
	}
	for {
		wait, err := d.store.Waiting(ctx, turnID)
		if err != nil || wait.Event != seq {
			return false, err
		}
		received, err := d.events.Received(ctx, turnID)
		if err != nil || received+1 != seq {
			return false, err
		}
		if restored, err := d.store.RestoreWaiting(ctx, wait, request); err != nil || restored {
			return restored, err
		}
	}
}

// tellContext tells the session's clients how full the context of its
// harness is, as data, from the turn's runner, says. What the context is
// only shows, so data that does not tell it is dropped, and the turn goes
// on.
func (d *Driver) tellContext(ctx context.Context, turn store.FollowedTurn, data json.RawMessage) error {
	var told events.ContextTold
	if json.Unmarshal(data, &told) != nil {
		slog.WarnContext(ctx, "drop a context that is not one", "turn", turn.ID)
		return nil
	}
	return d.events.TellContext(ctx, turn.SessionID, told)
}

// tellResources tells the session's clients how much of the CPU and memory
// of its sandbox is in use, as data, from the turn's runner, says. Data that
// does not tell it is dropped, as tellContext drops it.
func (d *Driver) tellResources(ctx context.Context, turn store.FollowedTurn, data json.RawMessage) error {
	var told events.ResourcesTold
	if json.Unmarshal(data, &told) != nil || told.CPU.Used < 0 || told.CPU.Limit < 0 {
		slog.WarnContext(ctx, "drop resources that are none", "turn", turn.ID)
		return nil
	}
	return d.events.TellResources(ctx, turn.SessionID, told)
}

// limit returns the turn's deadline, and the failure to report if the turn
// has not ended by then. The time that the turn waited for a person does not
// count toward MaxTurn, since its sandbox can sleep meanwhile.
func (d *Driver) limit(ctx context.Context, r *run) (time.Time, store.Failure) {
	waited, err := d.store.Waited(ctx, r.turn.ID)
	if err != nil {
		if ctx.Err() == nil {
			slog.ErrorContext(ctx, "read how long the turn waited for answers", "turn", r.turn.ID, "error", err)
		}
		// Looked at again soon.
		return time.Now().Add(d.again()), store.Failure{}
	}
	return r.limit(d.config, waited)
}

// limit returns the turn's deadline once it has waited for people for
// waited, and the failure to report then.
func (r *run) limit(config Config, waited time.Duration) (time.Time, store.Failure) {
	r.mu.Lock()
	defer r.mu.Unlock()
	at := r.dispatched.Add(config.MaxTurn + waited)
	failure := store.Failure{
		Reason: store.FailureTimedOut, Message: fmt.Sprintf("the turn ran for longer than %s", config.MaxTurn),
	}
	startup := r.dispatched.Add(config.MaxStartup)
	if !r.started && config.MaxStartup > 0 && startup.Before(at) {
		at = startup
		failure = store.Failure{Reason: store.FailureStartup, Message: r.holdup}
		if failure.Message == "" {
			failure.Message = "the harness did not start the turn"
		}
	}
	// The store records a cancelled turn as cancelled, whatever the failure.
	if stopped := r.stopping.Add(config.CancelGrace); !r.stopping.IsZero() && stopped.Before(at) {
		at = stopped
		failure = store.Failure{Reason: store.FailureRunner, Message: "the turn did not stop after it was cancelled"}
	}
	return at, failure
}

func (r *run) sandboxID() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.sandbox
}

// keep records the name of the session's sandbox.
func (r *run) keep(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sandbox = id
}

// hold records why the turn has not reached its runner yet.
func (r *run) hold(why string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.holdup = why
}

// wake reports whether the session is yet to record that its sandbox is
// awake, and takes it as recorded from now on.
func (r *run) wake() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	first := !r.woken
	r.woken = true
	return first
}

// reach records that the runner has the turn, and signals any cancellation
// and answers that came before.
func (r *run) reach(runner *sandbox.Runner) {
	r.mu.Lock()
	r.runner = runner
	stopping := !r.stopping.IsZero()
	r.mu.Unlock()
	if stopping {
		poke(r.follower.stop)
	}
	poke(r.follower.answers)
}

func (r *run) reached() *sandbox.Runner {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.runner
}

// start records that the harness is ready for the message, which moves the
// deadline.
func (r *run) start() {
	r.mu.Lock()
	r.started = true
	r.mu.Unlock()
	poke(r.changed)
}

// stop records that the turn was cancelled, and returns the runner to tell,
// if one has the turn.
func (r *run) stop() *sandbox.Runner {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopping.IsZero() {
		r.stopping = time.Now()
	}
	poke(r.asked)
	return r.runner
}

func (r *run) stopped() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return !r.stopping.IsZero()
}

// giveUp records why the turn is given up. The first reason wins.
func (r *run) giveUp(failure store.Failure) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.givenUp == nil {
		r.givenUp = &failure
	}
}

func (r *run) failure() *store.Failure {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.givenUp
}

// lose gives the turn up, since the session's sandbox is gone.
func (r *run) lose() {
	r.mu.Lock()
	r.gone = true
	r.mu.Unlock()
	r.giveUp(store.Failure{Reason: store.FailureSandboxLost, Message: "the session's sandbox is gone"})
}

func (r *run) lost() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.gone
}
