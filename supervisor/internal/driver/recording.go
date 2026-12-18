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
	snapshot, err := r.db.ReadTurnCheckpoint(ctx, r.execution.Owner.TurnID)
	if err != nil {
		return err
	}
	turn, cp := snapshot.Turn, snapshot.Checkpoint
	if turn.EndedAt != nil {
		return store.ErrTurnEnded
	}
	if r.writer == uuid.Nil || cp.WriterID != r.writer || turn.State != store.TurnRunning || (turn.Failure != nil && !stopping) ||
		turn.ExecutionID != r.execution.ExecutionID || turn.SessionID != r.execution.Owner.SessionID || turn.Seq != int(r.execution.Owner.TurnSeq) {
		return store.ErrChanged
	}
	record, err := turnrecord.Restore(snapshot.Items, snapshot.Requests)
	if err != nil {
		return fmt.Errorf("%w: restore turn: %w", turnrecord.ErrConflict, err)
	}
	r.saved = cp
	r.owner.turn.Clock, r.owner.turn.Checkpoint = snapshot.Clock, cp
	r.current = assembly{record: record, through: cp.RecordedSeq, output: cp.LastOutputSeq, digest: cp.Digest, started: turn.StartedAt != nil}
	return nil
}

// accept returns a change for publication only after its required save.
func (r *turnRecorder) accept(ctx context.Context, event sandbox.Event, now time.Time) (recordChange, error) {
	if r.err != nil {
		return recordChange{}, r.err
	}
	terminal := event.Name == "finished" || event.Name == "failed"
	if event.Seq <= r.target.Through {
		wantTerminal := r.target.Finished && event.Seq == r.target.Through
		if terminal != wantTerminal {
			r.err = fmt.Errorf("%w: terminal status at event %d", turnrecord.ErrConflict, event.Seq)
			return recordChange{}, r.err
		}
		r.progressAt = now
	}
	if r.prefix != nil {
		r.err = r.verify(ctx, event)
		return recordChange{replayed: true}, r.err
	}
	prev := r.current.output
	b, err := r.current.add(event)
	if err != nil {
		r.err = fmt.Errorf("%w: invalid event %d: %w", turnrecord.ErrConflict, event.Seq, err)
		return recordChange{}, r.err
	}
	if len(r.batch) == 0 {
		r.flushAt = now.Add(r.interval)
	}
	r.batch = append(r.batch, event)
	r.bytes += len(event.Name) + len(event.Data)
	var change recordChange
	if b.outcome != nil {
		change.ended, err = r.finish(ctx, *b.outcome)
		change.report = b.report
		return change, err
	}
	if b.flush || event.Seq == r.target.Through || r.bytes >= checkpointBytes || len(r.batch) >= checkpointEvents || due(now, r.flushAt) {
		change, err = r.save(ctx, b)
		if err != nil {
			return recordChange{}, err
		}
	}
	if r.current.output == event.Seq {
		kind, data := event.Name, string(event.Data)
		if b.start {
			kind, data = events.TurnStarted, "{}"
		}
		change.output = &events.Output{Seq: event.Seq, Prev: prev, PrevSaved: prev <= r.saved.LastOutputSeq, Type: kind, Data: data}
	}
	return change, nil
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

// A user can answer without advancing the runner position. In particular,
// a confirmation may need the answer that just committed on another node.
func (r *turnRecorder) rebase(ctx context.Context, b boundary) (boundary, error) {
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
