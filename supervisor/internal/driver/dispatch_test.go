package driver

import (
	"context"
	"errors"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

type blockedCreation struct {
	Sandboxes
	called chan uuid.UUID
	resume chan struct{}
}

func (s blockedCreation) Create(ctx context.Context, request sandbox.Request) (string, error) {
	select {
	case s.called <- request.Session:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	select {
	case <-s.resume:
		return s.Sandboxes.Create(ctx, request)
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func TestDispatchDuringPlacement(t *testing.T) {
	i, d, awake := runningSandbox(t)
	s := blockedCreation{i.service, make(chan uuid.UUID, 4), make(chan struct{})}
	d.sandboxes = s
	first := i.send(d, i.session(store.Agent{}), "needs a worker")
	cancelled := i.send(d, i.session(store.Agent{}), "will be cancelled")
	ready := i.send(d, &awake, "already awake")
	i.start(d)
	wantCreation := func(want uuid.UUID) {
		t.Helper()
		select {
		case got := <-s.called:
			if got != want {
				t.Fatalf("creating sandbox for %s, want %s", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("no placement for", want)
		}
	}
	wantCreation(first.SessionID)
	given := i.service.TurnWith(t, ready.ID.String())
	given.Tell("started", started)

	// New arrivals and the next turn of the awake session must be
	// reconsidered while the first creation is still blocked.
	if _, err := d.Cancel(t.Context(), cancelled.ID, store.Person{}, ""); err != nil {
		t.Fatal(err)
	}
	later := i.send(d, i.session(store.Agent{}), "also needs a worker")
	next := i.send(d, &awake, "same session")
	if i.turn(next.ID).State != store.TurnQueued {
		t.Fatal("second turn overtook the first in its session")
	}
	given.Tell("finished", finished)
	again := i.service.TurnWith(t, next.ID.String())
	again.Tell("started", started)
	if i.turn(later.ID).State != store.TurnQueued {
		t.Fatal("another turn took a worker out of order")
	}
	select {
	case id := <-s.called:
		t.Fatal("overlapping placement for", id)
	default:
	}

	close(s.resume)
	wantCreation(later.SessionID)
	for _, turn := range []store.Turn{first, later} {
		r := i.service.TurnWith(t, turn.ID.String())
		r.Tell("started", started)
		r.Tell("finished", finished)
	}
	again.Tell("finished", finished)
	for _, turn := range []store.Turn{first, ready, next, later} {
		if ended := i.ended(turn.ID); ended.State != store.TurnCompleted {
			t.Errorf("turn %s ended as %s", turn.ID, ended.State)
		}
	}
	if n := i.service.Activations(); n != 4 {
		t.Errorf("activations = %d, want 4", n)
	}
}

// Lose one reply after Substrate has done the work.
type stalledPlacement struct {
	Sandboxes
	name, step string
	stalled    atomic.Bool
	waiting    chan struct{}
}

func (s *stalledPlacement) stall(ctx context.Context) error {
	if s.stalled.CompareAndSwap(false, true) {
		close(s.waiting)
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}

func (s *stalledPlacement) Create(ctx context.Context, request sandbox.Request) (string, error) {
	uid, err := s.Sandboxes.Create(ctx, request)
	if err == nil && s.step == "create" && sandbox.ID(request.Atespace, request.Session) == s.name {
		return "", s.stall(ctx)
	}
	return uid, err
}

func (s *stalledPlacement) Sandbox(ctx context.Context, name string) (sandbox.Sandbox, error) {
	seen, err := s.Sandboxes.Sandbox(ctx, name)
	if err == nil && name == s.name && (s.step == "lookup" || s.step == "poll" && seen.State == sandbox.Running) {
		err = s.stall(ctx)
	}
	return seen, err
}

func (s *stalledPlacement) Resume(ctx context.Context, name string) (sandbox.Sandbox, error) {
	seen, err := s.Sandboxes.Resume(ctx, name)
	if err == nil && name == s.name && s.step == "poll" {
		select {
		case <-s.waiting:
		case <-ctx.Done():
			return sandbox.Sandbox{}, ctx.Err()
		}
	}
	return seen, err
}

func TestDispatchAfterStalledPlacement(t *testing.T) {
	for _, step := range []string{"create", "lookup", "poll"} {
		t.Run(step, func(t *testing.T) {
			t.Parallel()
			i, d, awake := runningSandbox(t)
			d.config.Sweep = time.Second
			first := i.send(d, i.session(store.Agent{}), "needs a worker")
			name := sandbox.ID("", first.SessionID)
			if step == "lookup" {
				if _, _, err := d.create(t.Context(), first.SessionID, "", "opencode", sandbox.Egress{}); err != nil {
					t.Fatal(err)
				}
			}
			s := &stalledPlacement{Sandboxes: i.service, name: name, step: step, waiting: make(chan struct{})}
			d.sandboxes = s
			i.start(d)
			select {
			case <-s.waiting:
			case <-time.After(3 * time.Second):
				t.Fatal("did not reach", step)
			}
			uid := i.service.UID(name)
			later := i.send(d, i.session(store.Agent{}), "also needs a worker")
			ready := i.send(d, &awake, "already awake")
			given := i.service.TurnWith(t, ready.ID.String())
			given.Tell("started", started)
			given.Tell("finished", finished)
			i.eventually("the driver is ready", d.Ready)
			i.eventually("the next placement starts", func() bool {
				return i.turn(later.ID).State != store.TurnQueued
			})
			for _, turn := range []store.Turn{later, first} {
				given := i.service.TurnWith(t, turn.ID.String())
				given.Tell("started", started)
				given.Tell("finished", finished)
			}
			for _, turn := range []store.Turn{first, later, ready} {
				if ended := i.ended(turn.ID); ended.State != store.TurnCompleted {
					t.Errorf("turn %s ended as %s", turn.ID, ended.State)
				}
			}
			got := i.sessionOf(first.SessionID)
			if uid == "" || got.Sandbox != name || got.SandboxUID != uid || got.SandboxState != store.SandboxAwake {
				t.Fatalf("sandbox %s (%s) %s, want %s (%s) awake", got.Sandbox, got.SandboxUID, got.SandboxState, name, uid)
			}
			if i.service.Woken(name) != 1 || i.service.Activations() != 3 {
				t.Fatalf("wakes %d, activations %d", i.service.Woken(name), i.service.Activations())
			}
		})
	}
}

type stalledPoll struct {
	Sandboxes
	polling chan struct{}
	checked bool
	full    bool
}

func (s *stalledPoll) Sandbox(ctx context.Context, _ string) (sandbox.Sandbox, error) {
	if !s.checked {
		s.checked = true
		return sandbox.Sandbox{UID: "original", State: sandbox.Asleep}, nil
	}
	close(s.polling)
	<-ctx.Done()
	return sandbox.Sandbox{}, ctx.Err()
}

func (s *stalledPoll) Resume(ctx context.Context, _ string) (sandbox.Sandbox, error) {
	<-s.polling
	if s.full {
		return sandbox.Sandbox{}, sandbox.ErrNoWorker
	}
	<-ctx.Done()
	return sandbox.Sandbox{}, ctx.Err()
}

func TestWakeUpDuringStalledPoll(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for _, full := range []bool{true, false} {
			s := &stalledPoll{polling: make(chan struct{}), full: full}
			d := New(testConfig(), s, nil, nil, nil)
			start := time.Now()
			err := d.wakeUp(t.Context(), uuid.New(), "sandbox", "original")
			if time.Since(start) != placing || errors.Is(err, sandbox.ErrNoWorker) != full {
				t.Fatalf("full=%v: placement returned %v after %s", full, err, time.Since(start))
			}
			d.inflight.Wait()
			if !full && time.Since(start) != d.config.MaxStartup {
				t.Fatalf("restore stopped after %s, want %s", time.Since(start), d.config.MaxStartup)
			}
		}
	})
}

func TestDispatchWithNoRoom(t *testing.T) {
	i, d, awake := runningSandbox(t)
	i.service.Room(1)
	first := i.session(store.Agent{})
	later := i.session(store.Agent{})
	waiting := i.send(d, first, "first")
	i.send(d, later, "later")
	ready := i.send(d, &awake, "can run")
	d.dispatch(t.Context())
	given := i.service.TurnWith(t, ready.ID.String())
	given.Tell("started", started)
	if i.sandbox(first) == "" || i.sandbox(later) != "" {
		t.Fatal("placement did not stop at the first turn without room")
	}
	// Its clients would show a sandbox that starts, not a turn that waits.
	starting := func() bool {
		t.Helper()
		_, told, err := i.events.SessionSnapshot(ctx, waiting.SessionID)
		if err != nil {
			t.Fatal(err)
		}
		_, found := told[events.SessionSandbox]
		return found
	}
	if starting() {
		t.Fatal("told of a sandbox that has no worker")
	}

	i.service.Room(2)
	d.dispatch(t.Context())
	if !starting() {
		t.Fatal("did not tell that the sandbox starts")
	}
	if i.service.Woken(i.sandbox(first)) != 1 || i.service.Woken(i.sandbox(later)) != 0 {
		t.Fatal("the next worker did not go to the first waiting turn")
	}
	other := i.service.TurnWith(t, waiting.ID.String())
	other.Tell("started", started)
	other.Tell("finished", finished)
	given.Tell("finished", finished)
	i.ended(ready.ID)
	i.ended(waiting.ID)
}

type blockedSleep struct {
	Sandboxes
	attempt chan string
	reply   chan struct{}
}

func (s blockedSleep) Suspend(ctx context.Context, name string, durable bool) (sandbox.Sandbox, error) {
	seen, err := s.Sandboxes.Suspend(ctx, name, durable)
	select {
	case s.attempt <- name:
	case <-ctx.Done():
		return sandbox.Sandbox{}, ctx.Err()
	}
	select {
	case <-s.reply:
		return seen, err
	case <-ctx.Done():
		return sandbox.Sandbox{}, ctx.Err()
	}
}

func (s blockedSleep) expect(t *testing.T, name string) {
	t.Helper()
	select {
	case got := <-s.attempt:
		if got != name {
			t.Fatalf("suspending %s, want %s", got, name)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no placement attempt before the periodic recheck")
	}
}

func TestDispatchWakeDuringFailedPlacement(t *testing.T) {
	i, d, busy := runningSandbox(t)
	s := blockedSleep{i.service, make(chan string, 3), make(chan struct{})}
	d.sandboxes = s
	i.service.Room(2)
	i.service.Operate(busy.Sandbox, 2)
	i.start(d)
	running := i.send(d, i.session(store.Agent{}), "using the other worker")
	given := i.service.TurnWith(t, running.ID.String())
	given.Tell("started", started)
	first := i.send(d, i.session(store.Agent{}), "needs a worker")
	s.expect(t, busy.Sandbox)

	// The only candidate refused sleep. Let the loop consume the wake
	// from the other turn ending before returning that refusal.
	given.Tell("finished", finished)
	i.ended(running.ID)
	i.left(d, running.ID)
	i.eventually("dispatch consumes the wake", func() bool { return len(d.wake) == 0 })
	close(s.reply)
	s.expect(t, busy.Sandbox)
	s.expect(t, given.Sandbox)
	next := i.service.TurnWith(t, first.ID.String())
	next.Tell("started", started)
	next.Tell("finished", finished)
	if ended := i.ended(first.ID); ended.State != store.TurnCompleted || i.service.Activations() != 2 {
		t.Fatalf("ended as %s with %d activations", ended.State, i.service.Activations())
	}
}

func TestDispatchWaitsForAnotherWake(t *testing.T) {
	i, d, session := runningSandbox(t)
	s := blockedSleep{i.service, make(chan string, 1), make(chan struct{})}
	d.sandboxes = s
	i.service.Room(1)
	i.start(d)
	waiting := i.send(d, &session, "ask")
	given := i.service.TurnWith(t, waiting.ID.String())
	given.Tell("started", started)
	given.Tell("approval.requested", asks)
	i.eventually("the turn waits", func() bool { return i.turn(waiting.ID).WaitingSince != nil })
	i.service.Operate(session.Sandbox, 3)
	first := i.send(d, i.session(store.Agent{}), "needs a worker")
	s.expect(t, session.Sandbox)
	i.send(d, &session, "behind the waiting turn")
	i.eventually("dispatch consumes the wake", func() bool { return len(d.wake) == 0 })
	close(s.reply)
	s.expect(t, session.Sandbox)
	select {
	case <-s.attempt:
		t.Fatal("retried again without a new wake")
	case <-time.After(150 * time.Millisecond):
	}
	if i.turn(first.ID).State != store.TurnQueued {
		t.Fatal("dispatched a turn without room")
	}
}

func TestDispatchRecordsQueueTime(t *testing.T) {
	i := install(t, func(c *Config) { c.Sweep = time.Minute })
	d := i.driverWithLog(i.log)
	turn := i.send(d, i.session(store.Agent{}), "hello")
	d.dispatch(t.Context())
	given := i.service.Turn(t)
	followed, err := i.store.FollowTurn(ctx, turn.ID)
	if err != nil {
		t.Fatal(err)
	}
	wait := followed.Clock.Dispatched.Sub(turn.CreatedAt)
	reply := httptest.NewRecorder()
	d.metrics.Handler().ServeHTTP(reply, httptest.NewRequest("GET", "/", nil))
	want := `aviary_turn_queue_duration_seconds_sum{harness="opencode"} ` + strconv.FormatFloat(wait.Seconds(), 'g', -1, 64)
	if !strings.Contains(reply.Body.String(), want+"\n") {
		t.Errorf("queue time should include placement, want %s", want)
	}
	given.Tell("started", started)
	given.Tell("finished", finished)
	i.ended(turn.ID)
}

func TestDispatchSkipsBusyIdleSandbox(t *testing.T) {
	i, d, oldest := runningSandbox(t)
	other := i.idle()
	name, uid, err := d.create(ctx, other.ID, "", "opencode", sandbox.Egress{})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.wakeUp(ctx, other.ID, name, uid); err != nil {
		t.Fatal(err)
	}
	i.service.Room(2)
	i.service.Operate(oldest.Sandbox, 1)
	turn := i.send(d, i.session(store.Agent{}), "needs a worker")
	d.dispatch(t.Context())
	if i.turn(turn.ID).State == store.TurnQueued {
		t.Fatal("a busy sandbox blocked placement despite another idle sandbox")
	}
	if i.service.State(oldest.Sandbox) != sandbox.Running || i.service.State(name) != sandbox.Asleep {
		t.Fatal("the busy sandbox should be left alone and the next idle one put to sleep")
	}
	given := i.service.TurnWith(t, turn.ID.String())
	given.Tell("started", started)
	given.Tell("finished", finished)
	i.ended(turn.ID)
	i.left(d, turn.ID)
}
