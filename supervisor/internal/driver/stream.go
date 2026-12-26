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
	window *semaphore.Weighted
	cancel context.CancelFunc
	done   <-chan error
}

// shared reports whether the event can share a checkpoint with others: a tool,
// or what is told ahead of one.
func shared(event sandbox.Event) bool {
	return event.Name == "tool.call" || event.Name == "tool.update" || event.Name == turnrecord.BodyPiece
}

func eventSize(event sandbox.Event) int {
	return len(event.Name) + len(event.Data)
}

// Only small ones share the window too. A larger event reserves it alone.
func eventWeight(event sandbox.Event) int64 {
	if shared(event) {
		return min(int64(eventSize(event)), checkpointBytes)
	}
	return checkpointBytes
}

var errOutputLimit = errors.New("the turn exceeded its output limit")

func replay(ctx context.Context, runner *sandbox.Runner, status sandbox.ExecutionStatus, saved store.TurnCheckpoint) stream {
	return readStream(ctx, func(ctx context.Context, send func(sandbox.Event) error) error {
		err := runner.Replay(ctx, status.Execution, status.After, limitedOutput(saved, send))
		if refused(err, sandbox.ReplayGap) {
			// A confirmation that this writer had given up on arrived after
			// the status. The next status tells whether anything is missing.
			return errDisconnected
		}
		return err
	})
}

// Check the actual stream before enqueueing, independently of the totals
// reported by the Runner. What it repeats is counted already.
func limitedOutput(saved store.TurnCheckpoint, send func(sandbox.Event) error) func(sandbox.Event) error {
	bytes := saved.GeneratedBytes
	return func(e sandbox.Event) error {
		if e.Seq > saved.RecordedSeq {
			bytes += int64(eventSize(e))
		}
		terminal := e.Name == "finished" || e.Name == "failed"
		if e.Seq > store.MaxTurnEvents || bytes > store.MaxTurnBytes ||
			!terminal && (e.Seq == store.MaxTurnEvents || bytes == store.MaxTurnBytes) {
			return errOutputLimit
		}
		return send(e)
	}
}

func readStream(ctx context.Context, read func(context.Context, func(sandbox.Event) error) error) stream {
	reading, cancel := context.WithCancel(ctx)
	input := make(chan sandbox.Event, toolBatchSize)
	window := semaphore.NewWeighted(checkpointBytes)
	done := make(chan error, 1)
	go func() {
		err := read(reading, func(event sandbox.Event) error {
			weight := eventWeight(event)
			if err := window.Acquire(reading, weight); err != nil {
				return err
			}
			select {
			case input <- event:
				return nil
			case <-reading.Done():
				window.Release(weight)
				return reading.Err()
			}
		})
		close(input)
		done <- err
	}()
	return stream{input, window, cancel, done}
}

// Receiving an event transfers its reservation to the consumer, including
// while it is held in connection.next. Closing discards the whole window.
func (s *stream) release(event sandbox.Event) {
	s.window.Release(eventWeight(event))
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
		return nil, d.publish(ctx, c, out)
	}
	event := c.next
	c.next = sandbox.Event{}
	// Keep the reservation through processing. The SSE parser can already
	// hold one more event while this one is being saved or published.
	defer c.stream.release(event)
	change, err := c.accept(ctx, event, time.Now())
	if err != nil {
		return nil, err
	}
	if change.replayed {
		return nil, c.confirm(ctx)
	}
	turn := c.recording.owner.turn
	if change.waited > 0 {
		d.metrics.Approved(turn.Harness, "cancelled", change.waited)
	}
	switch event.Name {
	case "started":
		if change.listening {
			select {
			case d.receive <- turn.SessionID:
			default: // The periodic scan also discovers committed starts.
			}
		}
		d.metrics.Started(turn.Harness, change.startup)
		d.readied(ctx, turn.SessionID, turn.ID, events.SandboxReady)
	case "context.update":
		err = d.tellContext(ctx, turn, event.Data)
	case "session.update":
		err = d.tellTitle(ctx, turn.SessionID, event.Data)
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
	if change.ended != nil {
		return change.ended, nil
	}
	if change.output != nil {
		if err := d.publish(ctx, c, *change.output); err != nil {
			return nil, err
		}
	}
	return nil, c.confirm(ctx)
}

func (d *Driver) publish(ctx context.Context, c *connection, out events.Output) error {
	rec := c.recording
	// After a missed publication, resume only when the database covers
	// the missing output. A log outage must not turn every delta into a write.
	if rec.missed && !out.PrevSaved {
		return nil
	}
	id := rec.owner.turn.ID
	out.Keep = c.window.Add(out)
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
	case errors.Is(err, errOutputLimit):
		r.giveUp(store.Failure{Reason: store.FailureOutputLimit, Message: errOutputLimit.Error()})
	case refused(err, sandbox.ReplayAhead), refused(err, sandbox.ReplayGap), errors.Is(err, sandbox.ErrEventTooLarge):
		r.giveUp(store.Failure{Reason: store.FailureRunner, Message: err.Error()})
	case errors.Is(err, turnrecord.ErrConflict):
		r.giveUp(store.Failure{Reason: store.FailureRunner, Message: "the runner history conflicts with the turn record"})
	}
	return nil
}
