package driver

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

const (
	checkpointBytes    = 64 << 10
	checkpointEvents   = 256
	checkpointInterval = 2 * time.Second
)

// assembly is the state after the last contiguous event in memory. It can
// be ahead of the database, but never authorizes a new execution.
type assembly struct {
	record          *turnrecord.Record
	through, output uint64
	digest          [sha256.Size]byte
	started         bool
}

// A snapshot can rewind a tool update that a later edit overwrites. The
// runner replays the original serialized JSON, so include even hidden events.
func extendDigest(previous [sha256.Size]byte, event sandbox.Event) [sha256.Size]byte {
	h := sha256.New()
	h.Write(previous[:])
	var header [16]byte
	binary.BigEndian.PutUint64(header[:8], event.Seq)
	binary.BigEndian.PutUint64(header[8:], uint64(len(event.Name)))
	h.Write(header[:])
	h.Write([]byte(event.Name))
	h.Write(event.Data)
	var digest [sha256.Size]byte
	h.Sum(digest[:0])
	return digest
}

type boundary struct {
	start      bool
	remembered *store.Remembered
	request    *turnrecord.Request
	outcome    *store.Outcome
	report     json.RawMessage
	flush      bool
}

func (a *assembly) add(event sandbox.Event) (boundary, error) {
	if event.Seq != a.through+1 || event.Seq > math.MaxInt64 {
		return boundary{}, fmt.Errorf("%w: event %d after %d", turnrecord.ErrConflict, event.Seq, a.through)
	}
	var b boundary
	switch event.Name {
	case "started":
		if a.started {
			return b, fmt.Errorf("%w: repeated started", turnrecord.ErrConflict)
		}
		before, err := rememberedBy(event.Data)
		if err != nil {
			return b, err
		}
		b.start, b.remembered, b.flush = true, before, true
		a.started = true
		a.output = event.Seq
	case "finished", "failed":
		outcome, report, err := runnerOutcome(event)
		if err != nil {
			return b, err
		}
		b.outcome, b.report = outcome, report
	default:
		if events.RunnerOutput(event.Name) {
			delta, err := a.record.Add(event.Name, string(event.Data))
			if err != nil {
				return b, err
			}
			b.request = delta.Request
			b.flush = delta.Begins || delta.ToolBoundary || delta.Request != nil
			a.output = event.Seq
		}
	}
	a.digest = extendDigest(a.digest, event)
	a.through = event.Seq
	return b, nil
}

// The input loop owns one recorder per stream. After a failed write,
// including a lost commit reply, resume from a fresh snapshot.
type turnRecorder struct {
	owner      *run
	grace      time.Duration
	db         *store.Store
	writer     uuid.UUID
	execution  sandbox.Execution
	saved      store.TurnCheckpoint
	current    assembly
	prefix     *assembly
	target     store.ReplayTarget
	progressAt time.Time
	interval   time.Duration
	flushAt    time.Time

	requestsChanged bool
	missed          bool

	// Keep one bounded batch to reapply over an answer racing the save.
	batch []sandbox.Event
	bytes int
	err   error
}

func (r *turnRecorder) restore(ctx context.Context, stopping bool) error {
	snapshot, record, err := r.db.RestoreTurn(ctx, r.execution.Owner.TurnID)
	if err != nil {
		return err
	}
	turn, cp := snapshot.Turn, snapshot.Checkpoint
	if r.writer == uuid.Nil || cp.WriterID != r.writer || turn.State != store.TurnRunning || (turn.Failure != nil && !stopping) ||
		turn.ExecutionID != r.execution.ExecutionID || turn.SessionID != r.execution.Owner.SessionID || turn.Seq != int(r.execution.Owner.TurnSeq) {
		return store.ErrChanged
	}
	r.saved = cp
	r.owner.turn.Clock, r.owner.turn.Checkpoint = snapshot.Clock, cp
	r.current = assembly{record: record, through: cp.RecordedSeq, output: cp.LastOutputSeq, digest: cp.Digest, started: turn.StartedAt != nil}
	return nil
}

func (r *turnRecorder) append(ctx context.Context, event sandbox.Event, now time.Time) (boundary, error) {
	if event.Seq <= r.target.Through {
		terminal := event.Name == "finished" || event.Name == "failed"
		wantTerminal := r.target.Finished && event.Seq == r.target.Through
		if terminal != wantTerminal {
			return boundary{}, fmt.Errorf("%w: terminal status at event %d", turnrecord.ErrConflict, event.Seq)
		}
		r.progressAt = now
	}
	if r.prefix != nil {
		return boundary{}, r.verify(ctx, event)
	}
	b, err := r.current.add(event)
	if err != nil {
		return boundary{}, fmt.Errorf("%w: invalid event %d: %w", turnrecord.ErrConflict, event.Seq, err)
	}
	if len(r.batch) == 0 {
		r.flushAt = now.Add(r.interval)
	}
	r.batch = append(r.batch, event)
	r.bytes += eventSize(event)
	return b, nil
}

func (r *turnRecorder) atLimit(now time.Time) bool {
	return r.current.through == r.target.Through || r.bytes >= checkpointBytes || len(r.batch) >= checkpointEvents || due(now, r.flushAt)
}

// accept returns a change for publication only after its required save.
func (c *connection) accept(ctx context.Context, event sandbox.Event, now time.Time) (recordChange, error) {
	r := c.recording
	if r.err != nil {
		return recordChange{}, r.err
	}
	replayed := r.prefix != nil
	prev := r.current.output
	b, err := r.append(ctx, event, now)
	if err != nil || replayed {
		r.err = err
		return recordChange{replayed: replayed}, err
	}
	var change recordChange
	if b.outcome != nil {
		change.ended, err = r.finish(ctx, *b.outcome)
		change.report = b.report
		return change, err
	}
	output := r.current.output == event.Seq
	if b.flush || r.atLimit(now) {
		if toolEvent(event) {
			c.appendTools(ctx, now)
		}
		change, err = r.save(ctx, b)
		if err != nil {
			c.outputs = nil
			return recordChange{}, err
		}
	}
	if output {
		kind, data := event.Name, string(event.Data)
		if b.start {
			kind, data = events.TurnStarted, "{}"
		}
		change.output = &events.Output{Seq: event.Seq, Prev: prev, PrevSaved: prev <= r.saved.LastOutputSeq, Type: kind, Data: data}
	}
	return change, nil
}

// Share a required checkpoint with consecutive tools already in the stream.
// Leave the next boundary or invalid event for the normal input loop.
func (c *connection) appendTools(ctx context.Context, now time.Time) {
	r := c.recording
	// This is the sole receiver. Take at most what was already queued.
	for range min(len(c.stream.events), toolBatchSize-1) {
		if r.atLimit(now) {
			return
		}
		e := <-c.stream.events
		if !toolEvent(e) || r.bytes+eventSize(e) > checkpointBytes {
			c.next = e
			return
		}
		prev := r.current.output
		if _, err := r.append(ctx, e, now); err != nil {
			c.next = e
			return
		}
		c.stream.release(e)
		c.outputs = append(c.outputs, events.Output{Seq: e.Seq, Prev: prev, PrevSaved: true, Type: e.Name, Data: string(e.Data)})
	}
}

type recordChange struct {
	output   *events.Output
	replayed bool
	startup  time.Duration
	waited   time.Duration
	report   json.RawMessage
	ended    *store.Turn
}

func (r *turnRecorder) flush(ctx context.Context) error {
	if r.err != nil || len(r.batch) == 0 {
		return r.err
	}
	_, err := r.save(ctx, boundary{})
	return err
}

// finish also handles a confirmed stop with no terminal runner event.
func (r *turnRecorder) finish(ctx context.Context, outcome store.Outcome) (*store.Turn, error) {
	if r.err != nil {
		return nil, r.err
	}
	if r.prefix != nil {
		return nil, fmt.Errorf("%w: unverified runner history", turnrecord.ErrConflict)
	}
	outcome.Incomplete = outcome.Incomplete || !r.caughtUp()
	change, err := r.save(ctx, boundary{outcome: &outcome})
	return change.ended, err
}

func (r *turnRecorder) save(ctx context.Context, b boundary) (recordChange, error) {
	write, cancel := context.WithTimeout(ctx, storeTimeout)
	defer cancel()
	change, err := r.commit(write, b)
	if errors.Is(err, store.ErrChanged) {
		b, err = r.rebase(write, b)
		if err == nil {
			change, err = r.commit(write, b)
		}
	}
	if err == nil && change.ended == nil {
		err = r.afterSave(write, b)
	}
	if err != nil {
		r.err = err
		return recordChange{}, err
	}
	r.current.record.MarkSaved()
	r.current.record.ReleaseSavedText()
	clear(r.batch)
	r.batch = r.batch[:0]
	r.bytes = 0
	r.flushAt = time.Time{}
	if change.ended != nil {
		r.err = store.ErrTurnEnded
	}
	return change, nil
}

// ReadTurnInput checks the writer, execution and event position. Each
// accepted answer accounts for exactly one revision at that position.
func (r *turnRecorder) mergeNewAnswers(input store.TurnInput) error {
	added, err := r.current.record.MergeAnswers(input.Requests)
	if err != nil {
		return err
	}
	if added == 0 || input.Checkpoint.Revision()-r.saved.Revision() != added {
		return store.ErrChanged
	}
	return nil
}

func (r *turnRecorder) rebase(ctx context.Context, b boundary) (boundary, error) {
	// A resolution already consumed its question and must be reapplied
	// over the accepted answer. Stopping can hide open requests.
	if b.request != nil && b.request.Resolved || b.outcome != nil && b.outcome.Unknown || r.owner.cancelled() {
		return r.reapply(ctx, b)
	}
	input, err := r.db.ReadTurnInput(ctx, r.saved, r.execution.ExecutionID)
	if err != nil {
		return boundary{}, err
	}
	if input.Clock.Cancelled != nil {
		return r.reapply(ctx, b)
	}
	if err := r.mergeNewAnswers(input); err != nil {
		return boundary{}, err
	}
	r.saved, r.owner.turn.Clock = input.Checkpoint, input.Clock
	r.requestsChanged = true
	return b, nil
}

func (r *turnRecorder) reapply(ctx context.Context, b boundary) (boundary, error) {
	candidate := *r
	if err := candidate.restore(ctx, b.outcome != nil && b.outcome.Unknown); err != nil {
		return boundary{}, err
	}
	next := candidate.saved
	if next.Revision() <= r.saved.Revision() || next.RecordedSeq != r.saved.RecordedSeq ||
		next.LastOutputSeq != r.saved.LastOutputSeq || next.Digest != r.saved.Digest {
		return boundary{}, store.ErrChanged
	}
	for _, event := range r.batch {
		change, err := candidate.current.add(event)
		if err != nil {
			return boundary{}, fmt.Errorf("%w: reapply event %d: %w", turnrecord.ErrConflict, event.Seq, err)
		}
		if b.outcome == nil {
			b = change
		}
	}
	r.saved, r.current = next, candidate.current
	return b, nil
}

func (r *turnRecorder) commit(ctx context.Context, b boundary) (recordChange, error) {
	changed, err := r.current.record.ChangedItems()
	if err != nil {
		return recordChange{}, err
	}
	p := store.TurnProgress{Through: r.current.through, LastOutput: r.current.output, Digest: r.current.digest, Items: changed}
	var next store.TurnCheckpoint
	var result recordChange
	switch {
	case b.outcome != nil:
		var final *store.TurnProgress
		if p.Through != r.saved.RecordedSeq {
			final = &p
		}
		turn, err := r.db.FinishTurnRecord(ctx, r.writer, r.saved, final, *b.outcome)
		if err != nil {
			return recordChange{}, err
		}
		return recordChange{ended: &turn}, nil
	case b.start:
		next, result.startup, err = r.db.StartTurnRecord(ctx, r.writer, r.saved, p, b.remembered)
	case b.request != nil:
		if b.request.Waiting() {
			since := time.Now()
			if p.Through < r.target.Through {
				since = r.progressAt
			}
			until := since.Add(r.grace)
			p.RecoveryDeadline = &until
		}
		next, result.waited, err = r.db.SaveTurnRequest(ctx, r.writer, r.saved, p, *b.request)
	default:
		next, err = r.db.SaveTurnCheckpoint(ctx, r.writer, r.saved, p)
	}
	if err == nil {
		r.saved = next
	}
	return result, err
}
