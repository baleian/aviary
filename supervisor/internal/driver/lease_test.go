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
	"aviary/supervisor/internal/metrics"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/sandbox/sandboxtest"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

func TestReadinessNeedsEachLoop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := New(Config{}, nil, nil, nil, nil)
		if d.Ready() {
			t.Fatal("ready before startup")
		}
		for _, test := range []struct {
			loop *atomic.Int64
			age  time.Duration
		}{
			{&d.lastDispatch, 3 * recheck},
			{&d.lastSweep, d.lease()},
			{&d.lastRenewal, d.lease()},
		} {
			last := time.Now().UnixNano()
			time.Sleep(test.age - time.Nanosecond)
			d.lastDispatch.Store(time.Now().UnixNano())
			d.lastSweep.Store(time.Now().UnixNano())
			d.lastRenewal.Store(time.Now().UnixNano())
			test.loop.Store(last)
			if !d.Ready() {
				t.Fatalf("not ready just before the %s deadline", test.age)
			}
			time.Sleep(time.Nanosecond)
			if d.Ready() {
				t.Fatalf("ready after a loop stalled for %s", test.age)
			}
		}
	})
}

type onClaim struct {
	events.Log
	claim func(context.Context, uuid.UUID, uuid.UUID, time.Duration) (bool, error)
}

func (l onClaim) Follow(ctx context.Context, turn, follower uuid.UUID, lease time.Duration) (bool, error) {
	return l.claim(ctx, turn, follower, lease)
}

func (i *installation) driverWithLog(log events.Log) *Driver {
	return New(i.config, i.service, i.store, events.New(log, time.Hour), metrics.New(nil))
}

func (i *installation) left(d *Driver, id uuid.UUID) {
	i.t.Helper()
	i.eventually("the follower leaves the turn", func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.following[id] == nil
	})
}

func TestDispatchAndSweepClaimATurnOnce(t *testing.T) {
	i := install(t, func(c *Config) { c.Sweep = time.Minute })
	claiming, resume := make(chan struct{}), make(chan struct{})
	var claims atomic.Int32
	d := i.driverWithLog(onClaim{i.log, func(ctx context.Context, turn, follower uuid.UUID, lease time.Duration) (bool, error) {
		if claims.Add(1) == 1 {
			close(claiming)
			select {
			case <-resume:
			case <-ctx.Done():
				return false, ctx.Err()
			}
		}
		return i.log.Follow(ctx, turn, follower, lease)
	}})
	turn := i.send(d, i.session(store.Agent{}), "hello")
	go d.dispatch(t.Context())
	select {
	case <-claiming:
	case <-time.After(5 * time.Second):
		t.Fatal("dispatch did not try to claim the turn")
	}

	// Both loops can see the turn before the dispatcher's claim returns.
	// Neither may claim or renew it yet.
	swept := make(chan struct{})
	go func() {
		d.renew(t.Context())
		d.sweep(t.Context())
		close(swept)
	}()
	select {
	case <-swept:
	case <-time.After(5 * time.Second):
		t.Fatal("the pending claim blocked the sweep")
	}
	close(resume)
	if got := claims.Load(); got != 1 {
		t.Errorf("claims = %d, want 1", got)
	}
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("finished", finished)
	if ended := i.ended(turn.ID); ended.State != store.TurnCompleted {
		t.Errorf("turn ended as %s", ended.State)
	}
	i.left(d, turn.ID)
}

// delayedLeave holds the reply to the first Leave after the log applied it.
type delayedLeave struct {
	events.Log
	left   chan uuid.UUID
	resume chan struct{}
}

func (l delayedLeave) Leave(ctx context.Context, turn, follower uuid.UUID) error {
	if err := l.Log.Leave(ctx, turn, follower); err != nil {
		return err
	}
	select {
	case l.left <- follower:
	case <-l.resume:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-l.resume:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestALateLeaveCannotReleaseTheNextLease(t *testing.T) {
	i := install(t, func(c *Config) { c.Sweep = time.Minute })
	log := delayedLeave{i.log, make(chan uuid.UUID), make(chan struct{})}
	d := i.driverWithLog(log)
	turn := i.send(d, i.session(store.Agent{}), "hello")
	first, stop := context.WithCancel(t.Context())
	d.dispatch(first)
	given := i.service.Turn(t)
	given.Tell("started", started)
	i.eventually("the first follower records the start", func() bool { return len(i.told(turn.ID)) == 1 })
	stop()
	var previous uuid.UUID
	select {
	case previous = <-log.left:
	case <-time.After(5 * time.Second):
		t.Fatal("the follower did not release the turn")
	}

	// Until Leave returns, neither renew nor start over.
	d.renew(t.Context())
	d.sweep(t.Context())
	other := uuid.New()
	if granted, err := i.log.Follow(ctx, turn.ID, other, time.Minute); err != nil || !granted {
		t.Errorf("turn reclaimed during release: granted = %t, %v", granted, err)
	}
	if err := i.log.Leave(ctx, turn.ID, other); err != nil {
		t.Fatal(err)
	}
	close(log.resume)
	i.left(d, turn.ID)
	d.sweep(t.Context())

	// A copy of the old release arrives after the same Supervisor has
	// taken the turn again.
	if err := i.log.Leave(ctx, turn.ID, previous); err != nil {
		t.Fatal(err)
	}
	if granted, err := i.log.Follow(ctx, turn.ID, other, time.Minute); err != nil || granted {
		t.Errorf("a third follower got the turn = %t, %v", granted, err)
	}
	given.Tell("finished", finished)
	if ended := i.ended(turn.ID); ended.State != store.TurnCompleted {
		t.Errorf("turn ended as %s", ended.State)
	}
	i.left(d, turn.ID)
}

func TestAClaimWithALostReplyCanBeRetried(t *testing.T) {
	i := install(t, func(c *Config) { c.Sweep = time.Minute })
	d := i.driverWithLog(onClaim{i.log, func(ctx context.Context, turn, follower uuid.UUID, lease time.Duration) (bool, error) {
		if _, err := i.log.Follow(ctx, turn, follower, lease); err != nil {
			return false, err
		}
		return false, errors.New("claim reply lost")
	}})
	turn := i.send(d, i.session(store.Agent{}), "hello")
	d.dispatch(t.Context())
	i.left(d, turn.ID)
	if granted, err := i.log.Follow(ctx, turn.ID, uuid.New(), time.Minute); err != nil || !granted {
		t.Errorf("the failed claim left the turn leased: granted = %t, %v", granted, err)
	}
}

func TestARefusedOrCancelledClaimCanBeRetried(t *testing.T) {
	i := install(t, func(c *Config) { c.Sweep = time.Minute })
	claiming, cancel := context.WithCancel(t.Context())
	defer cancel()
	d := i.driverWithLog(onClaim{i.log, func(ctx context.Context, turn, follower uuid.UUID, lease time.Duration) (bool, error) {
		granted, err := i.log.Follow(ctx, turn, follower, lease)
		if granted {
			cancel()
		}
		return granted, err
	}})
	turn := i.send(d, i.session(store.Agent{}), "hello")
	other := uuid.New()
	if granted, err := i.log.Follow(ctx, turn.ID, other, time.Minute); err != nil || !granted {
		t.Fatalf("another follower got the turn = %t, %v", granted, err)
	}
	d.dispatch(t.Context())
	i.left(d, turn.ID)
	if err := i.log.Leave(ctx, turn.ID, other); err != nil {
		t.Fatal(err)
	}
	d.follow(claiming, turn.ID)
	i.left(d, turn.ID)
	d.sweep(t.Context())
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("finished", finished)
	if ended := i.ended(turn.ID); ended.State != store.TurnCompleted {
		t.Errorf("turn ended as %s", ended.State)
	}
	i.left(d, turn.ID)
}

type onRenew struct {
	events.Log
	renew func(context.Context, uuid.UUID, uuid.UUID, time.Duration) (bool, error)
}

func (l onRenew) Renew(ctx context.Context, turn, follower uuid.UUID, lease time.Duration) (bool, error) {
	return l.renew(ctx, turn, follower, lease)
}

func TestALateRenewalCannotReclaimAReleasedTurn(t *testing.T) {
	i := install(t, func(c *Config) { c.Sweep = time.Minute })
	entered, resume := make(chan struct{}), make(chan struct{})
	var delay atomic.Bool
	d := i.driverWithLog(onRenew{i.log, func(ctx context.Context, turn, follower uuid.UUID, lease time.Duration) (bool, error) {
		if delay.Load() {
			close(entered)
			select {
			case <-resume:
			case <-ctx.Done():
				return false, ctx.Err()
			}
		}
		return i.log.Renew(ctx, turn, follower, lease)
	}})
	turn := i.send(d, i.session(store.Agent{}), "hello")
	d.dispatch(t.Context())
	given := i.service.Turn(t)
	given.Tell("started", started)
	delay.Store(true)
	renewed := make(chan struct{})
	go func() {
		d.renew(t.Context())
		close(renewed)
	}()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("renewal did not start")
	}
	given.Tell("finished", finished)
	i.left(d, turn.ID)
	select {
	case resume <- struct{}{}:
		<-renewed
	case <-renewed:
		t.Fatal("renewal timed out before the turn was released")
	}
	if granted, err := i.log.Follow(ctx, turn.ID, uuid.New(), time.Minute); err != nil || !granted {
		t.Errorf("the late renewal reclaimed the turn: granted = %t, %v", granted, err)
	}
}

func TestWriterHandoffRechecksTheLease(t *testing.T) {
	i := install(t, func(c *Config) { c.Sweep = time.Minute })
	renewed, resume := make(chan uuid.UUID, 1), make(chan struct{})
	var checks atomic.Int32
	first := i.driverWithLog(onRenew{i.log, func(ctx context.Context, turn, follower uuid.UUID, lease time.Duration) (bool, error) {
		held, err := i.log.Renew(ctx, turn, follower, lease)
		if checks.Add(1) == 1 {
			renewed <- follower
			select {
			case <-resume:
			case <-ctx.Done():
				return false, ctx.Err()
			}
		}
		return held, err
	}})
	turn := i.send(first, i.session(store.Agent{}), "run once")
	first.dispatch(t.Context())
	// Lose the lease while the successful renewal reply is in flight.
	select {
	case id := <-renewed:
		if err := i.log.Leave(ctx, turn.ID, id); err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no renewal before claiming the writer")
	}
	second := i.driverWithLog(i.log)
	second.sweep(t.Context())
	given := i.service.Turn(t)
	before, err := storetest.ReadRecord(ctx, i.store, turn.ID)
	if err != nil {
		t.Fatal(err)
	}
	close(resume)
	i.left(first, turn.ID)
	after, err := storetest.ReadRecord(ctx, i.store, turn.ID)
	if err != nil || after.Checkpoint != before.Checkpoint || checks.Load() != 2 {
		t.Fatalf("after late renewal = %+v, %v, checks = %d", after.Checkpoint, err, checks.Load())
	}
	given.Tell("started", started)
	given.Tell("finished", finished)
	if ended := i.ended(turn.ID); ended.State != store.TurnCompleted {
		t.Fatalf("ended = %+v", ended)
	}
	i.left(second, turn.ID)
}

type slowMaintenance struct {
	*sandboxtest.Service
	calls atomic.Int32
}

func (s *slowMaintenance) Draining(ctx context.Context, _ []string) ([]sandbox.Assignment, error) {
	s.calls.Add(1)
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestSlowMaintenanceDoesNotHoldUpRenewalsOrRecovery(t *testing.T) {
	i := install(t)
	slow := &slowMaintenance{Service: i.service}
	d := New(i.config, slow, i.store, i.events, metrics.New(nil))
	turn := i.send(d, i.session(store.Agent{}), "hello")
	i.start(d)
	given := i.service.Turn(t)
	given.Tell("started", started)
	i.eventually("maintenance has started", func() bool { return slow.calls.Load() > 0 })

	// Leave maintenance blocked past both the lease and the next look.
	time.Sleep((lookEvery + 1) * i.config.Sweep)
	if calls := slow.calls.Load(); calls != 1 {
		t.Errorf("overlapping looks at the sandboxes: %d", calls)
	}
	if granted, err := i.log.Follow(ctx, turn.ID, uuid.New(), d.lease()); err != nil || granted {
		t.Fatalf("another follower got the turn during maintenance = %t, %v", granted, err)
	}
	// Only a sweep can find this cancellation.
	i.cancel(turn.ID, false)
	given.Stopped(t)
	given.Tell("finished", map[string]string{"stop_reason": "cancelled"})
	if ended := i.ended(turn.ID); ended.State != store.TurnCancelled {
		t.Errorf("turn ended as %s", ended.State)
	}
	i.left(d, turn.ID)
}

func TestSlowRecoveryDoesNotHoldUpRenewals(t *testing.T) {
	i := install(t)
	// A dispatched turn whose Supervisor is gone will be claimed in a sweep.
	other := i.send(i.driverWithLog(i.log), i.session(store.Agent{}), "other")
	if at, err := i.store.DispatchTurn(ctx, other.ID); err != nil || at.IsZero() {
		t.Fatalf("dispatch = %v, %v", at, err)
	}
	var claims atomic.Int32
	d := i.driverWithLog(onClaim{i.log, func(ctx context.Context, turn, follower uuid.UUID, lease time.Duration) (bool, error) {
		if turn == other.ID {
			claims.Add(1)
			<-ctx.Done()
			return false, ctx.Err()
		}
		return i.log.Follow(ctx, turn, follower, lease)
	}})
	turn := i.send(d, i.session(store.Agent{}), "hello")
	i.start(d)
	given := i.service.Turn(t)
	given.Tell("started", started)
	i.eventually("a sweep tries to take over the other turn", func() bool { return claims.Load() > 0 })
	time.Sleep(d.lease() + i.config.Sweep)
	if granted, err := i.log.Follow(ctx, turn.ID, uuid.New(), d.lease()); err != nil || granted {
		t.Fatalf("another follower got the turn during recovery = %t, %v", granted, err)
	}
	given.Tell("finished", finished)
	if ended := i.ended(turn.ID); ended.State != store.TurnCompleted {
		t.Errorf("turn ended as %s", ended.State)
	}
	i.left(d, turn.ID)
}

type slowRenewal struct {
	events.Log
	calls atomic.Int32
	slow  int32
}

func (l *slowRenewal) Renew(ctx context.Context, turn, follower uuid.UUID, lease time.Duration) (bool, error) {
	if l.calls.Add(1) <= l.slow {
		<-ctx.Done()
		return false, ctx.Err()
	}
	return true, nil
}

func TestSlowRenewalDoesNotHoldUpOtherTurns(t *testing.T) {
	testRenewals(t, 1, 100)
}

func TestRenewalsAreBoundedWhenTheLogStalls(t *testing.T) {
	testRenewals(t, 100, renewalWorkers)
}

// Count how many renewals start before any blocked request times out.
func testRenewals(t *testing.T, slow, want int32) {
	synctest.Test(t, func(t *testing.T) {
		log := &slowRenewal{slow: slow}
		d := New(Config{Sweep: time.Second}, nil, nil, events.New(log, time.Hour), nil)
		following, cancel := context.WithCancel(t.Context())
		defer cancel()
		for range 100 {
			turn := uuid.New()
			d.following[turn] = &follower{turnID: turn, id: uuid.New(), cancel: cancel}
		}
		done := make(chan struct{})
		start := time.Now()
		go func() {
			d.renew(following)
			close(done)
		}()
		synctest.Wait()
		if got := log.calls.Load(); got != want {
			t.Fatalf("renewals started before the first timeout = %d, want %d", got, want)
		}
		select {
		case <-done:
			if elapsed := time.Since(start); elapsed > d.config.Sweep {
				t.Errorf("renewal took %v, longer than one interval", elapsed)
			}
		case <-time.After(d.lease()):
			t.Fatal("renewal did not time out within a lease")
		}
		if slow == 1 && time.Since(start) >= d.config.Sweep {
			t.Error("one request took the whole renewal interval")
		}
		if following.Err() != nil {
			t.Error("a timeout stopped a follower")
		}
	})
}
