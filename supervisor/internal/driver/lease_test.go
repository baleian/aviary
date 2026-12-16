package driver

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/metrics"
	"aviary/supervisor/internal/store"
)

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
	i := install(t)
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

	// The turn is already dispatched. A sweep can see it before the
	// dispatcher's claim returns, but must neither claim nor renew it.
	swept := make(chan struct{})
	go func() {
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

	// Until Leave returns, a sweep must neither renew nor start over.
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

type renewalLog struct {
	events.Log
	beforeRenew func()
}

func (l *renewalLog) Renew(ctx context.Context, turn, follower uuid.UUID, lease time.Duration) (bool, error) {
	l.beforeRenew()
	return l.Log.Renew(ctx, turn, follower, lease)
}

func TestALateRenewalCannotReclaimAReleasedTurn(t *testing.T) {
	i := install(t, func(c *Config) { c.Sweep = time.Minute })
	log := &renewalLog{Log: i.log}
	d := i.driverWithLog(log)
	turn := i.send(d, i.session(store.Agent{}), "hello")
	d.dispatch(t.Context())
	given := i.service.Turn(t)
	given.Tell("started", started)
	log.beforeRenew = func() {
		given.Tell("finished", finished)
		i.left(d, turn.ID)
	}
	d.sweep(t.Context())
	if granted, err := i.log.Follow(ctx, turn.ID, uuid.New(), time.Minute); err != nil || !granted {
		t.Errorf("the late renewal reclaimed the turn: granted = %t, %v", granted, err)
	}
}
