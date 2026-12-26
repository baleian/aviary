package driver

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

func TestTurnClockBoundaries(t *testing.T) {
	for _, test := range []struct {
		name   string
		setup  func(*store.TurnClock, time.Time)
		after  time.Duration
		reason string
	}{
		{"startup", func(c *store.TurnClock, now time.Time) { c.Started = false }, time.Minute, store.FailureStartup},
		{"run", func(c *store.TurnClock, now time.Time) { c.Waited = time.Minute }, 11 * time.Minute, store.FailureTimedOut},
		{"cancellation", func(c *store.TurnClock, now time.Time) {
			c.Waiting = &now
			at := now.Add(-3 * time.Second)
			c.Cancelled = &at
		}, 7 * time.Second, store.FailureRunner},
		{"recovery", func(c *store.TurnClock, now time.Time) {
			at := now.Add(2 * time.Second)
			c.Deadline = &at
		}, 2 * time.Second, store.FailureRunner},
		{"recovery during a wait", func(c *store.TurnClock, now time.Time) {
			c.Waiting = &now
			at := now.Add(2 * time.Second)
			c.Deadline = &at
		}, 2 * time.Second, store.FailureRunner},
		{"cancelled just before the limit", func(c *store.TurnClock, now time.Time) {
			c.Dispatched = now.Add(-10*time.Minute + time.Second)
			c.Cancelled = &now
		}, 10 * time.Second, store.FailureRunner},
		{"stopping at the limit", func(c *store.TurnClock, now time.Time) {
			c.Dispatched = now.Add(-10 * time.Minute)
			c.Cancelled, c.Limit = &now, &store.Failure{Reason: store.FailureTimedOut}
		}, 10 * time.Second, store.FailureTimedOut},
		{"earliest", func(c *store.TurnClock, now time.Time) {
			c.Cancelled = &now
			at := now.Add(time.Second)
			c.Deadline = &at
		}, time.Second, store.FailureRunner},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				config := Config{MaxTurn: 10 * time.Minute, MaxStartup: time.Minute, CancelGrace: 10 * time.Second}
				now := time.Now()
				clock := store.TurnClock{Dispatched: now, Started: true}
				test.setup(&clock, now)
				time.Sleep(test.after - time.Nanosecond)
				for _, want := range []bool{false, true, true} {
					// Each fresh follower starts with the same persisted clock.
					r := run{turn: store.FollowedTurn{Clock: clock}}
					at, why := r.limit(config)
					if due(time.Now(), at) != want || why.Reason != test.reason {
						t.Fatalf("at %v: deadline %v, failure %+v", time.Since(now), at.Sub(now), why)
					}
					time.Sleep(time.Nanosecond)
				}
			})
		})
	}
}

// Without the limits, only a runner that owes something ends a turn.
func TestTurnClockWithoutLimits(t *testing.T) {
	now := time.Now()
	config := Config{CancelGrace: time.Second, Recovery: time.Minute}
	for _, test := range []struct {
		name  string
		clock store.TurnClock
		// answered is when the first unconfirmed answer was given.
		answered time.Time
		want     time.Time
	}{
		{"startup", store.TurnClock{}, time.Time{}, time.Time{}},
		{"run", store.TurnClock{Started: true}, time.Time{}, time.Time{}},
		{"wait", store.TurnClock{Started: true, Waiting: &now}, time.Time{}, time.Time{}},
		{"answer", store.TurnClock{Started: true}, now, now.Add(time.Minute)},
		{"answer beside a question", store.TurnClock{Started: true, Waiting: &now}, now, now.Add(time.Minute)},
		{"recovery", store.TurnClock{Started: true, Deadline: &now}, time.Time{}, now},
		{"cancellation", store.TurnClock{Started: true, Cancelled: &now}, now, now.Add(time.Second)},
	} {
		r := run{turn: store.FollowedTurn{Clock: test.clock}, answered: test.answered}
		r.turn.Clock.Dispatched = now.Add(-time.Hour)
		if at, why := r.limit(config); !at.Equal(test.want) || !at.IsZero() && why.Reason != store.FailureRunner {
			t.Errorf("%s: limit %v, %+v, want %v", test.name, at, why, test.want)
		}
	}
	for holdup, want := range map[string]string{
		"no route": "the runner was out of reach for 1m0s: no route",
		"":         "the runner told nothing more of the turn for 1m0s",
	} {
		r := run{turn: store.FollowedTurn{Clock: store.TurnClock{Started: true, Deadline: &now}}, holdup: holdup}
		if _, why := r.limit(config); why.Message != want {
			t.Errorf("failure %q, want %q", why.Message, want)
		}
	}
	for _, test := range []struct{ startup, turn, want, waking time.Duration }{
		{0, 0, 0, Recovery}, {time.Minute, 0, time.Minute, time.Minute}, {0, time.Hour, time.Hour, time.Hour},
		{time.Minute, time.Hour, time.Minute, time.Minute}, {time.Hour, time.Minute, time.Minute, time.Minute},
		{time.Second, time.Hour, time.Second, CancelGrace},
	} {
		d := New(Config{MaxStartup: test.startup, MaxTurn: test.turn}, nil, nil, nil, nil)
		if got := d.startupLimit(); got != test.want {
			t.Errorf("startup within %v of a turn of %v: %v, want %v", test.startup, test.turn, got, test.want)
		}
		if got := d.waking(); got != test.waking {
			t.Errorf("waking a sandbox within %v of a turn of %v: %v, want %v", test.startup, test.turn, got, test.waking)
		}
	}
}

func TestCommandEndsWithoutLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := New(Config{}, nil, nil, nil, nil)
		start := time.Now()
		err := d.command(t.Context(), &run{follower: &follower{}}, time.Minute, func(ctx context.Context, _ *run) error {
			<-ctx.Done()
			return nil
		})
		if took := time.Since(start); !errors.Is(err, context.DeadlineExceeded) || took != time.Minute {
			t.Fatalf("a command that hangs ended with %v after %v", err, took)
		}
	})
}

func TestCommandJoinsInterruptedWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := New(Config{MaxTurn: time.Hour}, nil, nil, nil, nil)
		r := &run{follower: &follower{stop: make(chan struct{}, 1)}}
		r.turn.Clock.Dispatched = time.Now()
		var left atomic.Bool
		err := d.command(t.Context(), r, time.Minute, func(ctx context.Context, state *run) error {
			poke(state.follower.stop)
			<-ctx.Done()
			state.turn.Sandbox = "late"
			left.Store(true)
			return nil
		})
		if !errors.Is(err, errInterrupted) || !left.Load() || r.turn.Sandbox != "" {
			t.Fatalf("interrupted command: %v, joined %v, sandbox %q", err, left.Load(), r.turn.Sandbox)
		}
	})
}

func TestLeaseSafetyDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		log := onRenew{nil, func(ctx context.Context, turn, id uuid.UUID, lease time.Duration) (bool, error) {
			time.Sleep(lease + time.Nanosecond)
			return true, nil
		}}
		d := New(Config{Sweep: time.Second}, nil, nil, nil, nil)
		d.events = events.New(log, time.Hour)
		live, stop := context.WithCancel(t.Context())
		defer stop()
		f := &follower{cancel: stop, expires: time.Now().Add(d.lease())}
		f.timer = time.AfterFunc(d.lease(), func() { d.expireLease(f) })
		defer f.timer.Stop()
		renewed := make(chan error, 1)
		go func() { renewed <- d.checkLease(t.Context(), f) }()
		time.Sleep(d.lease() - time.Nanosecond)
		if live.Err() != nil {
			t.Fatal("lease expired too early")
		}
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		if live.Err() == nil {
			t.Fatal("an outstanding request extended the lease")
		}
		if err := <-renewed; !errors.Is(err, store.ErrChanged) {
			t.Fatalf("late response: %v", err)
		}
		if err := d.checkLease(live, f); !errors.Is(err, context.Canceled) {
			t.Fatalf("renewal after loss: %v", err)
		}
	})
}

func TestInputPriority(t *testing.T) {
	now := time.Now()
	past := now.Add(-time.Minute)
	cfg := Config{MaxTurn: time.Minute, CancelGrace: time.Minute}
	for _, tc := range []struct {
		name                     string
		state                    string
		cancelled                *time.Time
		dispatched               time.Time
		connected, parked, input bool
		seq                      uint64
		// stalls is when the turn can have stalled.
		stalls time.Time
		want   action
	}{
		{"cancel during preparation", store.TurnDispatching, &now, now, false, false, false, 0, time.Time{}, endCancelled},
		{"cancel while reading", store.TurnRunning, &now, now, true, false, true, 5, time.Time{}, cancelExecution},
		{"deadline during stream", store.TurnRunning, nil, past, true, false, true, 5, time.Time{}, checkLimit},
		{"cancel grace expired", store.TurnRunning, &past, now, true, false, true, 5, time.Time{}, checkLimit},
		{"answer while parked", store.TurnRunning, nil, now, false, true, true, 0, time.Time{}, readInput},
		{"still parked", store.TurnRunning, nil, now, false, true, false, 0, time.Time{}, waitForInput},
		{"ready to resume", store.TurnRunning, nil, now, false, false, false, 0, time.Time{}, attachRunner},
		{"event before answer", store.TurnRunning, nil, now, true, false, true, 5, time.Time{}, applyEvent},
		{"no progress", store.TurnRunning, nil, now, true, false, false, 0, now, checkProgress},
		{"no progress yet", store.TurnRunning, nil, now, true, false, false, 0, now.Add(1), waitForInput},
		{"answer before progress", store.TurnRunning, nil, now, true, false, true, 0, now, readInput},
		{"event before progress", store.TurnRunning, nil, now, true, false, false, 5, now, applyEvent},
		{"cancel before progress", store.TurnRunning, &now, now, true, false, false, 0, now, cancelExecution},
	} {
		var r run
		r.turn.State = tc.state
		r.turn.Clock = store.TurnClock{Dispatched: tc.dispatched, Cancelled: tc.cancelled}
		c := connection{parked: tc.parked, input: tc.input, stallsAt: tc.stalls}
		if tc.connected {
			c.runner = sandbox.RunnerAt("http://localhost")
		}
		c.next.Seq = tc.seq
		if got, _ := c.plan(&r, cfg, now); got != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, got, tc.want)
		}
	}
	// A turn that stops is not asked for its progress any more.
	r := run{stopAcknowledged: true}
	r.turn.State, r.turn.Clock = store.TurnRunning, store.TurnClock{Dispatched: now, Cancelled: &now}
	c := connection{runner: sandbox.RunnerAt("http://localhost"), stallsAt: now}
	if got, at := c.plan(&r, cfg, now); got != waitForInput || !at.Equal(now.Add(cfg.CancelGrace)) {
		t.Errorf("stopping: got %d until %v", got, at)
	}
}
