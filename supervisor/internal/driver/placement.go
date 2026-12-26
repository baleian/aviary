package driver

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

// A non-preemptible operation cannot borrow the last place. With only
// one place, senders can take turns but cannot run alongside each other.
func senderPlaces(total int) int {
	return max(1, total-1)
}

// CheckDelegation prevents a synchronous call from waiting on the
// caller's own place. This check does not reserve a place ahead of the
// queue. Dispatch still competes with other work in the usual order.
func (d *Driver) CheckDelegation(ctx context.Context, sender store.Person, caller, target uuid.UUID) error {
	if sender.IsZero() {
		return nil
	}
	if caller != target {
		total, err := d.sandboxes.WorkerPlaces(ctx, "")
		if err != nil {
			return err
		}
		room, err := d.store.HasWorkerRoom(ctx, sender, target, senderPlaces(total))
		if err != nil {
			return err
		}
		if room {
			return nil
		}
	}
	return store.ErrWorkerLimit
}

// A temporary reservation protects a worker place or an upload.
// A dispatched turn holds its own place even if its Supervisor dies.
type reservation struct {
	ctx   context.Context
	token uuid.UUID
	stop  context.CancelFunc
	done  chan struct{}
}

func (d *Driver) reserve(ctx context.Context, sender store.Person, session uuid.UUID, turn *store.QueuedTurn, workspaceUID string) (*reservation, error) {
	var limit int
	if !sender.IsZero() {
		var harness string
		if turn != nil && turn.Sandbox == "" {
			harness = turn.Harness
		}
		total, err := d.sandboxes.WorkerPlaces(ctx, harness)
		if err != nil {
			return nil, err
		}
		if total <= 0 {
			return nil, sandbox.ErrNoWorker
		}
		limit = senderPlaces(total)
	} else if workspaceUID == "" {
		return nil, nil
	}
	lease := max(storeTimeout, d.lease())
	until := time.Now().Add(lease)
	var token uuid.UUID
	var err error
	if workspaceUID != "" {
		token, err = d.store.ReserveWorkspace(ctx, sender, session, workspaceUID, limit, lease)
		if err == nil && token == uuid.Nil {
			return nil, sandbox.ErrOperating
		}
	} else {
		token, err = d.store.ReserveWorkerPlace(ctx, sender, session, turn, limit, lease)
	}
	if err != nil {
		return nil, err
	}
	if token == uuid.Nil {
		return nil, store.ErrChanged
	}
	return keepReservation(ctx, token, lease, until, d.store.RenewWorkerPlace), nil
}

// Stop the operation before another Supervisor can reclaim the reservation.
func keepReservation(ctx context.Context, token uuid.UUID, lease time.Duration, until time.Time, extend func(context.Context, uuid.UUID, time.Duration) (bool, error)) *reservation {
	renew, stop := context.WithCancel(ctx)
	p := &reservation{ctx: renew, token: token, stop: stop, done: make(chan struct{})}
	go func() {
		defer close(p.done)
		defer stop()
		ticker := time.NewTicker(lease / 3)
		defer ticker.Stop()
		expiry := time.NewTimer(time.Until(until))
		defer expiry.Stop()
		for {
			select {
			case <-renew.Done():
				return
			case <-expiry.C:
				return
			case <-ticker.C:
				start := time.Now()
				write, cancel := context.WithDeadline(store.Internal(renew), until)
				renewed, err := extend(write, token, lease)
				cancel()
				if renew.Err() != nil || !time.Now().Before(until) {
					return
				}
				if err != nil {
					slog.ErrorContext(ctx, "renew reservation", "reservation", token, "error", err)
				} else if !renewed {
					return
				} else {
					until = start.Add(lease)
					expiry.Reset(time.Until(until))
				}
			}
		}
	}()
	return p
}

func (p *reservation) close() {
	p.stop()
	<-p.done
}

func (d *Driver) releasePlace(ctx context.Context, p *reservation) {
	if p == nil {
		return
	}
	p.close()
	release, done := toEnd(ctx)
	defer done()
	if err := d.store.ReleaseWorkerPlace(release, p.token); err != nil {
		slog.ErrorContext(ctx, "release worker place", "error", err)
	}
}

// toEnd returns a context for writing that something has ended, although the
// request that began it may be over.
func toEnd(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(store.Internal(context.WithoutCancel(ctx)), storeTimeout)
}

// usePlace stops a temporary user if its reservation cannot be renewed.
// Only a resuming turn can displace another wait of the same sender.
func (d *Driver) usePlace(ctx context.Context, sender store.Person, session uuid.UUID, workspaceUID string, reclaim bool) (context.Context, func(), error) {
	p, err := d.reserve(ctx, sender, session, nil, workspaceUID)
	if reclaim && errors.Is(err, store.ErrWorkerLimit) && d.makeRoomFor(ctx, sender) {
		// Another Supervisor may have taken the freed place. Retry once.
		p, err = d.reserve(ctx, sender, session, nil, workspaceUID)
	}
	if errors.Is(err, store.ErrWorkerLimit) {
		return nil, nil, sandbox.ErrNoWorker
	}
	if err != nil {
		return nil, nil, err
	}
	if p == nil {
		return ctx, func() {}, nil
	}
	return p.ctx, func() {
		d.releasePlace(ctx, p)
		d.Wake()
	}, nil
}
