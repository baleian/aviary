package driver

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/metrics"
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
		total, err := d.sandboxes.WorkerPlaces(ctx)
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
	d.metrics.Refused(metrics.SenderWorkerFull)
	return store.ErrWorkerLimit
}

// The lease covers only preparation or a temporary user of a sandbox.
// A dispatched turn holds its own place even if its Supervisor dies.
type workerPlace struct {
	ctx   context.Context
	token uuid.UUID
	stop  context.CancelFunc
	done  chan struct{}
}

func (d *Driver) reserve(ctx context.Context, sender store.Person, session uuid.UUID, turn *store.QueuedTurn, workspaceUID string) (*workerPlace, error) {
	var limit int
	if !sender.IsZero() {
		total, err := d.sandboxes.WorkerPlaces(ctx)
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
	renew, stop := context.WithCancel(ctx)
	p := &workerPlace{ctx: renew, token: token, stop: stop, done: make(chan struct{})}
	go func() {
		defer close(p.done)
		defer stop()
		ticker := time.NewTicker(lease / 3)
		defer ticker.Stop()
		for {
			select {
			case <-renew.Done():
				return
			case <-ticker.C:
				start := time.Now()
				write, cancel := context.WithDeadline(renew, until)
				renewed, err := d.store.RenewWorkerPlace(write, token, lease)
				cancel()
				if renew.Err() != nil || !time.Now().Before(until) {
					return
				}
				if err != nil {
					slog.ErrorContext(ctx, "renew worker place", "session", session, "error", err)
				} else if !renewed {
					return
				} else {
					until = start.Add(lease)
				}
			}
		}
	}()
	return p, nil
}

func (d *Driver) releasePlace(ctx context.Context, p *workerPlace) {
	if p == nil {
		return
	}
	p.stop()
	<-p.done
	release, done := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer done()
	if err := d.store.ReleaseWorkerPlace(release, p.token); err != nil {
		slog.ErrorContext(ctx, "release worker place", "error", err)
	}
}

// usePlace stops a temporary user if its reservation cannot be renewed.
func (d *Driver) usePlace(ctx context.Context, sender store.Person, session uuid.UUID, workspaceUID string) (context.Context, func(), error) {
	p, err := d.reserve(ctx, sender, session, nil, workspaceUID)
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
