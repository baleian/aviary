package driver

import (
	"context"
	"errors"
	"log/slog"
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
func replay(ctx context.Context, runner *sandbox.Runner, execution sandbox.Execution) stream {
	reading, cancel := context.WithCancel(ctx)
	input := make(chan sandbox.Event)
	done := make(chan error, 1)
	go func() {
		send := func(event sandbox.Event) error {
			select {
			case input <- event:
				return nil
			case <-reading.Done():
				return reading.Err()
			}
		}
		err := runner.Replay(reading, execution, 0, send)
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

func (d *Driver) consume(ctx context.Context, rec *turnRecorder, event sandbox.Event) (*store.Turn, error) {
	change, err := rec.accept(ctx, event, time.Now())
	if err != nil || change.replayed {
		return nil, err
	}
	turn := rec.owner.turn
	if change.waited > 0 {
		d.metrics.Approved(turn.Harness, "cancelled", change.waited)
	}
	switch event.Name {
	case "started":
		d.metrics.Started(turn.Harness, change.startup)
		d.readied(ctx, turn.SessionID, turn.ID, events.SandboxReady)
	case "context.update":
		err = d.tellContext(ctx, turn, event.Data)
	case "resources.update":
		err = d.tellResources(ctx, turn, event.Data)
	case "finished":
		if change.report != nil {
			err = d.tellContext(ctx, turn, change.report)
		}
	}
	if err != nil {
		slog.WarnContext(ctx, "publish session observation", "turn", turn.ID, "error", err)
	}
	if change.output != nil {
		// After a missed publication, resume only when the database covers
		// the missing output. A log outage must not turn every delta into a write.
		if rec.missed && !change.output.PrevSaved {
			return nil, nil
		}
		err = d.events.Publish(ctx, turn.ID, rec.writer, *change.output)
		rec.missed = err != nil
		switch {
		case errors.Is(err, events.ErrLeaseLost):
			return nil, store.ErrChanged
		case errors.Is(err, events.ErrConflict):
			return nil, turnrecord.ErrConflict
		case err != nil:
			slog.WarnContext(ctx, "publish turn output", "turn", turn.ID, "error", err)
		}
	}
	return change.ended, nil
}

func disconnected(r *run, err error) error {
	switch {
	case errors.Is(err, store.ErrChanged), refused(err, sandbox.StaleControl), refused(err, sandbox.StaleTurn):
		return store.ErrChanged
	case refused(err, sandbox.ReplayAhead), refused(err, sandbox.ReplayGap), errors.Is(err, sandbox.ErrEventTooLarge):
		r.giveUp(store.Failure{Reason: store.FailureRunner, Message: err.Error()})
	case errors.Is(err, turnrecord.ErrConflict):
		r.giveUp(store.Failure{Reason: store.FailureRunner, Message: "the runner history conflicts with the turn record"})
	}
	return nil
}
