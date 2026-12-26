package driver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

// senderPlaces returns how many of the workers' places one signed-in sender
// may have, or zero for any number. A non-preemptible operation cannot
// borrow the last place, so a limited sender leaves it to others. With only
// one place, senders take turns.
func (d *Driver) senderPlaces(total int) int {
	limit := d.config.MaxActiveSessionsPerSender
	if limit == 0 {
		return 0
	}
	return max(1, min(limit, total-1))
}

// places returns how many sandboxes the workers hold at once, and how many
// of them may be the sender's, or zero for any number.
func (d *Driver) places(ctx context.Context, sender store.Person, harness string) (total, own int, err error) {
	total, err = d.sandboxes.WorkerPlaces(ctx, harness)
	if !sender.IsZero() {
		own = d.senderPlaces(total)
	}
	return total, own, err
}

// CanStart reports whether a queued turn of the target gets a place at some
// time although the waiter's turn waits for it.
func (d *Driver) CanStart(ctx context.Context, sender store.Person, waiter, target uuid.UUID) (bool, error) {
	total, own, err := d.places(ctx, sender, "")
	if err != nil {
		return false, err
	}
	return d.store.CanStart(ctx, sender, waiter, target, store.Limits{Places: total, PlacesPerSender: own})
}

// Waiting is why a turn is still in the queue.
type Waiting struct {
	// For is one of the values of v1.Queued.WaitsFor.
	For string
	// Limit is how many places the sender's sessions may hold, and Holders
	// are those that do, while the turn waits for one of them.
	Limit   int
	Holders []store.PlaceHolder
}

// Waits tells what a queued turn waits for, as this moment has it.
func (d *Driver) Waits(ctx context.Context, turn store.Turn) (Waiting, error) {
	if ahead, err := d.store.HasTurnAhead(ctx, turn); err != nil || ahead {
		return Waiting{For: v1.WaitsForTurn}, err
	}
	_, own, err := d.places(ctx, turn.Sender, "")
	if err != nil || own == 0 {
		return Waiting{For: v1.WaitsForWorker}, err
	}
	holders, err := d.store.PlaceHolders(ctx, turn.Sender)
	if err != nil {
		return Waiting{}, err
	}
	// The turn takes the place that its own session holds, if it holds one.
	reuses := slices.ContainsFunc(holders, func(h store.PlaceHolder) bool { return h.ID == turn.SessionID })
	if len(holders) < own || reuses {
		return Waiting{For: v1.WaitsForWorker}, nil
	}
	return Waiting{For: v1.WaitsForSender, Limit: own, Holders: holders}, nil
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
		total, own, err := d.places(ctx, sender, harness)
		if err != nil {
			return nil, err
		}
		if total <= 0 {
			return nil, sandbox.ErrNoWorker
		}
		limit = own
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
		return nil, nil, fmt.Errorf("%w: %w", sandbox.ErrNoWorker, err)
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
