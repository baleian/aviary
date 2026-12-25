package driver

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
)

// A follower reserves one stream locally from before the claim until after
// release. Its ID belongs to this attempt, so a late Leave cannot release
// a later lease held by the same Supervisor.
type follower struct {
	turnID, id uuid.UUID
	controlSeq int64
	// Protected by Driver.mu. Only set while the lease needs renewal.
	cancel  context.CancelFunc
	expires time.Time
	timer   *time.Timer
	// Keep cancellations and answers that arrive during the claim.
	stop, answers chan struct{}
}

func (d *Driver) lease() time.Duration {
	return 3 * d.config.Sweep
}

func (d *Driver) follow(ctx context.Context, turnID uuid.UUID) {
	d.followWith(ctx, turnID, d.run)
}

func (d *Driver) followWith(ctx context.Context, turnID uuid.UUID, run func(context.Context, *follower)) {
	d.mu.Lock()
	if d.following[turnID] != nil || ctx.Err() != nil {
		d.mu.Unlock()
		return
	}
	f := &follower{
		turnID: turnID, id: uuid.New(),
		stop: make(chan struct{}, 1), answers: make(chan struct{}, 1),
	}
	d.following[turnID] = f
	d.mu.Unlock()

	until := time.Now().Add(d.lease())
	claiming, done := context.WithDeadline(ctx, until)
	mine, err := d.events.Follow(claiming, turnID, f.id, d.lease())
	done()
	if err != nil {
		slog.ErrorContext(ctx, "claim turn lease", "turn", turnID, "error", err)
		// A lost reply may have left the lease in the log.
		d.release(ctx, f)
		return
	}
	if !mine {
		d.forgetFollower(f)
		return
	}
	if ctx.Err() != nil {
		d.release(ctx, f)
		return
	}
	following, cancel := context.WithCancelCause(ctx)
	d.mu.Lock()
	f.cancel = func() { cancel(store.ErrChanged) }
	f.expires = until
	f.timer = time.AfterFunc(time.Until(until), func() { d.expireLease(f) })
	d.mu.Unlock()
	d.inflight.Go(func() {
		defer d.release(ctx, f)
		defer cancel(nil)
		run(following, f)
		// A renewal can return after a normal release. Report a loss
		// only when it actually stopped the follower.
		if context.Cause(following) == store.ErrChanged {
			slog.WarnContext(ctx, "turn lease lost", "turn", turnID)
		}
	})
}

// Read the version before renewing. If another follower took over while
// either call was in flight, the lease or the conditional claim will fail.
func (d *Driver) takeTurn(ctx context.Context, f *follower) (store.FollowedTurn, error) {
	for {
		turn, err := d.store.FollowTurn(ctx, f.turnID)
		if err != nil {
			return store.FollowedTurn{}, err
		}
		// Asking about a quarantined turn in vain must not churn the
		// database writer.
		if turn.Failure != nil && turn.Clock.Deadline != nil && due(time.Now(), *turn.Clock.Deadline) {
			if err := d.stopQuarantined(ctx, &run{turn: turn, follower: f}); err != nil {
				return store.FollowedTurn{}, store.ErrChanged
			}
		}
		if err := d.checkLease(ctx, f); err != nil {
			return store.FollowedTurn{}, err
		}
		turn.Checkpoint, err = d.store.ClaimTurnWriter(ctx, turn.Checkpoint, f.id)
		if !errors.Is(err, store.ErrChanged) {
			f.controlSeq = turn.Checkpoint.Revision()
			return turn, err
		}
	}
}

// stopQuarantined ends what still runs a quarantined turn once its runner can
// be reached, and waits as long as ctx allows for it to end.
func (d *Driver) stopQuarantined(ctx context.Context, r *run) error {
	for {
		_, err := d.stopTarget(ctx, r)
		if !errors.Is(err, errStopping) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d.again()):
		}
	}
}

// Count from the start of the request. A late response cannot restore
// authority after the previously confirmed interval ran out.
func (d *Driver) checkLease(ctx context.Context, f *follower) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	until := time.Now().Add(d.lease())
	held, err := d.events.Renew(ctx, f.turnID, f.id, d.lease())
	d.mu.Lock()
	defer d.mu.Unlock()
	if err == nil && !held || f.timer != nil && (f.cancel == nil || !time.Now().Before(f.expires)) {
		d.cancelLease(f)
		return store.ErrChanged
	}
	if err != nil {
		return err
	}
	if f.timer != nil && until.After(f.expires) {
		f.expires = until
		f.timer.Reset(time.Until(until))
	}
	return ctx.Err()
}

func (d *Driver) expireLease(f *follower) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !time.Now().Before(f.expires) {
		d.cancelLease(f)
	}
}

// Caller holds d.mu. Release owns the local reservation until Leave returns.
func (d *Driver) cancelLease(f *follower) {
	if f.cancel != nil {
		f.cancel()
		f.cancel = nil
	}
}

func (d *Driver) release(ctx context.Context, f *follower) {
	d.mu.Lock()
	f.cancel = nil
	if f.timer != nil {
		f.timer.Stop()
	}
	d.mu.Unlock()
	// Release even on shutdown so another Supervisor can take over.
	leaving, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer done()
	if err := d.events.Leave(leaving, f.turnID, f.id); err != nil {
		slog.ErrorContext(ctx, "release turn lease", "turn", f.turnID, "error", err)
	}
	d.forgetFollower(f)
}

func (d *Driver) forgetFollower(f *follower) {
	d.mu.Lock()
	if d.following[f.turnID] == f {
		delete(d.following, f.turnID)
	}
	d.mu.Unlock()
}

// Limit concurrent requests to the log independently of the number of turns.
const renewalWorkers = 16

func (d *Driver) renew(ctx context.Context) {
	defer func() { d.lastRenewal.Store(time.Now().UnixNano()) }()
	d.mu.Lock()
	mine := make(chan *follower, len(d.following))
	for _, f := range d.following {
		if f.cancel != nil {
			mine <- f
		}
	}
	d.mu.Unlock()
	close(mine)
	if len(mine) == 0 {
		return
	}

	// Leave the next interval free to retry, even if the log stalls.
	round, stop := context.WithTimeout(ctx, d.config.Sweep)
	defer stop()
	var workers sync.WaitGroup
	for range min(renewalWorkers, len(mine)) {
		workers.Go(func() {
			for round.Err() == nil {
				f, ok := <-mine
				if !ok {
					return
				}
				d.renewLease(round, f)
			}
		})
	}
	workers.Wait()
	if len(mine) > 0 && ctx.Err() == nil {
		slog.WarnContext(ctx, "turn leases not renewed in time", "remaining", len(mine))
	}
}

func (d *Driver) renewLease(ctx context.Context, f *follower) {
	request, done := context.WithTimeout(ctx, min(time.Second, d.config.Sweep/2))
	defer done()
	err := d.checkLease(request, f)
	if err != nil && !errors.Is(err, store.ErrChanged) && ctx.Err() != context.Canceled {
		slog.ErrorContext(ctx, "renew turn lease", "turn", f.turnID, "error", err)
	}
}

func (d *Driver) tell(turnID uuid.UUID, what func(*follower) chan struct{}) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if f := d.following[turnID]; f != nil {
		poke(what(f))
	}
}
