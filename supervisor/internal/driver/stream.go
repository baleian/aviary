package driver

import (
	"context"
	"errors"
	"time"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

type stream struct {
	events <-chan sandbox.Event
	cancel context.CancelFunc
	done   <-chan error
}

// The reader may hold one more event (bounded by the parser's 8 MiB
// limit). Backpressure reaches the HTTP body while the owner is busy.
func replay(ctx context.Context, runner *sandbox.Runner, execution sandbox.Execution, after uint64) stream {
	reading, cancel := context.WithCancel(ctx)
	input := make(chan sandbox.Event)
	done := make(chan error, 1)
	go func() {
		received := false
		send := func(event sandbox.Event) error {
			received = true
			select {
			case input <- event:
				return nil
			case <-reading.Done():
				return reading.Err()
			}
		}
		err := runner.Replay(reading, execution, int64(after), send)
		if err == nil && !received && after > 0 && reading.Err() == nil {
			// An older writer could count the terminal event before EndTurn.
			err = runner.Replay(reading, execution, int64(after-1), func(event sandbox.Event) error {
				if event.Seq == after && event.Name != "finished" && event.Name != "failed" {
					return nil
				}
				return send(event)
			})
		}
		close(input)
		done <- err
	}()
	return stream{input, cancel, done}
}

func (s *stream) close() error {
	if s.cancel == nil {
		return nil
	}
	s.cancel()
	err := <-s.done
	*s = stream{}
	return err
}

type cursor struct {
	after     uint64
	rewinding bool
}

func (d *Driver) consume(ctx context.Context, r *run, pos *cursor, event sandbox.Event) (*store.Outcome, error) {
	if pos.rewinding {
		// Keep any surviving history until the runner can supply the first event.
		if err := d.events.Rewind(ctx, r.turn.ID); err != nil {
			return nil, err
		}
		pos.rewinding = false
	}
	outcome, err := d.record(ctx, r, event)
	if err != nil {
		return nil, err
	}
	if outcome != nil {
		// Only EndTurn commits the outcome. A successor may still need this event.
		received, err := d.events.Received(ctx, r.turn.ID)
		if err != nil {
			return nil, err
		}
		if received < event.Seq-1 {
			return nil, events.ErrGap
		}
		return outcome, nil
	}
	pos.after = event.Seq
	switch event.Name {
	case "started", "approval.requested", "approval.resolved", "surface.waiting", "surface.answered", "surface.cancelled":
		if err := r.refresh(ctx, d); err != nil {
			return nil, err
		}
		return nil, d.checkAnswers(ctx, r)
	}
	return nil, nil
}

func (d *Driver) disconnected(ctx context.Context, r *run, pos *cursor, err error) error {
	switch {
	case errors.Is(err, store.ErrChanged), refused(err, sandbox.StaleControl), refused(err, sandbox.StaleTurn):
		return store.ErrChanged
	case refused(err, sandbox.ReplayAhead), refused(err, sandbox.ReplayGap), errors.Is(err, sandbox.ErrEventTooLarge):
		r.giveUp(store.Failure{Reason: store.FailureRunner, Message: err.Error()})
	case errors.Is(err, turnrecord.ErrConflict):
		r.giveUp(store.Failure{Reason: store.FailureRunner, Message: "the runner history conflicts with the turn record"})
	case errors.Is(err, events.ErrGap):
		check, done := context.WithTimeout(ctx, min(time.Second, d.config.Sweep))
		defer done()
		if err := d.checkLease(check, r.follower); err != nil {
			return err
		}
		*pos = cursor{rewinding: true}
	}
	return nil
}
