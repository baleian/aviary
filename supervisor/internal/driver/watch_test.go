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

func TestCommandJoinsInterruptedWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := New(Config{MaxTurn: time.Hour}, nil, nil, nil, nil)
		r := &run{follower: &follower{stop: make(chan struct{}, 1)}}
		r.turn.Clock.Dispatched = time.Now()
		var left atomic.Bool
		err := d.command(t.Context(), r, func(ctx context.Context, state *run) error {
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
		want                     action
	}{
		{"cancel during preparation", store.TurnDispatching, &now, now, false, false, false, 0, endCancelled},
		{"cancel while reading", store.TurnRunning, &now, now, true, false, true, 5, cancelExecution},
		{"deadline during stream", store.TurnRunning, nil, past, true, false, true, 5, checkLimit},
		{"cancel grace expired", store.TurnRunning, &past, now, true, false, true, 5, checkLimit},
		{"answer while parked", store.TurnRunning, nil, now, false, true, true, 0, readInput},
		{"still parked", store.TurnRunning, nil, now, false, true, false, 0, waitForInput},
		{"ready to resume", store.TurnRunning, nil, now, false, false, false, 0, attachRunner},
		{"event before answer", store.TurnRunning, nil, now, true, false, true, 5, applyEvent},
	} {
		var r run
		r.turn.State = tc.state
		r.turn.Clock = store.TurnClock{Dispatched: tc.dispatched, Cancelled: tc.cancelled}
		c := connection{parked: tc.parked, input: tc.input}
		if tc.connected {
			c.runner = sandbox.RunnerAt("http://localhost")
		}
		c.next.Seq = tc.seq
		if got, _ := c.plan(&r, cfg, now); got != tc.want {
			t.Errorf("%s: got %d, want %d", tc.name, got, tc.want)
		}
	}
}
