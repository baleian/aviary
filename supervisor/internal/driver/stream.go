package driver

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"golang.org/x/sync/semaphore"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

const toolBatchSize = 64

type stream struct {
	events <-chan sandbox.Event
	tools  <-chan sandbox.Event
	window *semaphore.Weighted
	cancel context.CancelFunc
	done   <-chan error
}

func toolEvent(event sandbox.Event) bool {
	return event.Name == "tool.call" || event.Name == "tool.update"
}

func eventSize(event sandbox.Event) int {
	return len(event.Name) + len(event.Data)
}

func replay(ctx context.Context, runner *sandbox.Runner, execution sandbox.Execution) stream {
	reading, cancel := context.WithCancel(ctx)
	input := make(chan sandbox.Event)
	tools := make(chan sandbox.Event, toolBatchSize)
	window := semaphore.NewWeighted(checkpointBytes)
	done := make(chan error, 1)
	go func() {
		// The single reader must drain queued tools before sending another
		// kind of event or EOF on the unbuffered channel.
		drain := func() error {
			if err := window.Acquire(reading, checkpointBytes); err != nil {
				return err
			}
			window.Release(checkpointBytes)
			return nil
		}
		send := func(event sandbox.Event) error {
			dst := input
			if toolEvent(event) && eventSize(event) < checkpointBytes {
				if err := window.Acquire(reading, int64(eventSize(event))); err != nil {
					return err
				}
				dst = tools
			} else if err := drain(); err != nil {
				return err
			}
			select {
			case dst <- event:
				return nil
			case <-reading.Done():
				return reading.Err()
			}
		}
		err := runner.Replay(reading, execution, 0, send)
		if waitErr := drain(); err == nil {
			err = waitErr
		}
		close(input)
		done <- err
	}()
	return stream{input, tools, window, cancel, done}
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

func (d *Driver) apply(ctx context.Context, c *connection) (*store.Turn, error) {
	// Return to the input loop between publications so stops and deadlines
	// still take priority when the log is slow.
	if len(c.outputs) > 0 {
		out := c.outputs[0]
		c.outputs[0] = events.Output{}
		c.outputs = c.outputs[1:]
		return nil, d.publish(ctx, c.recording, out)
	}
	event := c.next
	c.next = sandbox.Event{}
	change, err := c.accept(ctx, event, time.Now())
	if err != nil || change.replayed {
		return nil, err
	}
	turn := c.recording.owner.turn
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
		return nil, d.publish(ctx, c.recording, *change.output)
	}
	return change.ended, nil
}

func (d *Driver) publish(ctx context.Context, rec *turnRecorder, out events.Output) error {
	// After a missed publication, resume only when the database covers
	// the missing output. A log outage must not turn every delta into a write.
	if rec.missed && !out.PrevSaved {
		return nil
	}
	id := rec.owner.turn.ID
	err := d.events.Publish(ctx, id, rec.writer, out)
	rec.missed = err != nil
	switch {
	case errors.Is(err, events.ErrLeaseLost):
		return store.ErrChanged
	case errors.Is(err, events.ErrConflict):
		return turnrecord.ErrConflict
	case err != nil:
		slog.WarnContext(ctx, "publish turn output", "turn", id, "error", err)
	}
	return nil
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
