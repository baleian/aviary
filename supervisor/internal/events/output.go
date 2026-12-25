package events

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
)

var (
	ErrLeaseLost  = errors.New("turn stream lease lost")
	ErrConflict   = errors.New("conflicting turn output")
	ErrTTL        = errors.New("stream lifetime must be at least one millisecond")
	ErrPersistent = errors.New("stream has no expiry")
)

// ToolPreview carries a committed tool patch and its source references.
const ToolPreview = "tool.preview"

// RunnerOutput is the allowlist of runner events passed directly to
// clients. The supervisor supplies its own start and final notices.
func RunnerOutput(kind string) bool {
	switch kind {
	case "message.delta", "thought.delta", "tool.call", "tool.update",
		"plan.update", "mcp.unsupported", "subagent.started",
		"approval.requested", "approval.resolved",
		"surface.update", "surface.waiting", "surface.answered", "surface.cancelled":
		return true
	}
	return false
}

// Output names an event in the runner's sequence. Session-only events can
// separate two outputs, so Prev, not Seq-1, links them. The final notice
// uses the last output's sequence and its own stream ID.
type Output struct {
	Seq, Prev  uint64
	Type, Data string
	Begins     bool
	// PrevSaved permits a new suffix when the database has the preceding
	// output but the stream expired or missed its publication.
	PrevSaved bool
	// Keep is the first output that the stream still has to hold, or 0 for
	// all of them. It may hold some earlier ones too.
	Keep uint64
}

func OutputID(seq uint64) string { return strconv.FormatUint(seq, 10) + "-0" }

func (o Output) Event() (Event, error) {
	if o.Seq > math.MaxInt64 || o.Type != TurnStarted && o.Type != ToolPreview && !RunnerOutput(o.Type) && !IsLast(o.Type) {
		return Event{}, ErrConflict
	}
	prev := strconv.FormatUint(o.Prev, 10)
	id := OutputID(o.Seq)
	if IsLast(o.Type) {
		if o.Seq != o.Prev {
			return Event{}, ErrGap
		}
		id = prev + "-1"
	} else if o.Seq <= o.Prev {
		return Event{}, ErrGap
	}
	return Event{ID: id, Prev: prev, Type: o.Type, Data: o.Data, Begins: o.Begins}, nil
}

// SequenceAfter checks the link to a database snapshot or the previous
// output before a reader applies this event.
func (e Event) SequenceAfter(prev uint64) (uint64, error) {
	number, _, _ := strings.Cut(e.ID, "-")
	seq, err := strconv.ParseUint(number, 10, 63)
	if err != nil {
		return 0, ErrGap
	}
	want, err := (Output{Seq: seq, Prev: prev, Type: e.Type}).Event()
	if err != nil || e.ID != want.ID || e.Prev != want.Prev {
		return 0, ErrGap
	}
	return seq, nil
}

func (s *Streams) Publish(ctx context.Context, turnID, follower uuid.UUID, output Output) error {
	if IsLast(output.Type) {
		return ErrConflict
	}
	return s.log.Publish(ctx, turnID, follower, output, s.kept)
}

func (s *Streams) PublishLast(ctx context.Context, turn store.Turn, follower uuid.UUID, last uint64, canceller string) error {
	if turn.EndedAt == nil {
		return ErrConflict
	}
	kind, data := Last(turn, canceller)
	encoded, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return s.log.Publish(ctx, turn.ID, follower, Output{Seq: last, Prev: last, PrevSaved: true, Type: kind, Data: string(encoded)}, s.kept)
}

func (s *Streams) Tail(ctx context.Context, id uuid.UUID) (string, error) {
	return s.log.Tail(ctx, id)
}

// A Tail fixes a stream position for a history read. Events, when present,
// is the complete suffix from the requested checkpoint through that position.
type Tail struct {
	Through uint64
	Events  []Event
}

// A final notice requires a fresh database snapshot, even when its
// sequence number matches the last stored output.
func ParseTail(id string) (Tail, error) {
	if id == Start {
		return Tail{}, nil
	}
	number, kind, _ := strings.Cut(id, "-")
	seq, err := strconv.ParseUint(number, 10, 63)
	if err != nil || kind != "0" {
		return Tail{}, ErrGap
	}
	return Tail{Through: seq}, nil
}

func (s *Streams) OutputTail(ctx context.Context, id uuid.UUID) (Tail, error) {
	last, err := s.Tail(ctx, id)
	if err != nil {
		return Tail{}, err
	}
	return ParseTail(last)
}

type tailReader interface {
	ReadTails(ctx context.Context, after map[uuid.UUID]uint64, maxBytes int) (map[uuid.UUID]Tail, error)
}

// ReadTails lets a remote log return short suffixes along with their bounds.
func (s *Streams) ReadTails(ctx context.Context, after map[uuid.UUID]uint64, maxBytes int) (map[uuid.UUID]Tail, error) {
	if batch, ok := s.log.(tailReader); ok && len(after) > 1 {
		return batch.ReadTails(ctx, after, maxBytes)
	}
	tails := make(map[uuid.UUID]Tail, len(after))
	for id := range after {
		last, err := s.OutputTail(ctx, id)
		if err != nil {
			return nil, err
		}
		tails[id] = last
	}
	return tails, nil
}

func (s *Streams) Retention() time.Duration { return s.kept }

// SessionSnapshot returns the most recent observations at a fixed stream
// position. Queued tasks are already covered by the session's history.
func (s *Streams) SessionSnapshot(ctx context.Context, id uuid.UUID) (string, map[string]Event, error) {
	last, err := s.Tail(ctx, id)
	if err != nil {
		return "", nil, err
	}
	newest := make(map[string]Event)
	for after := Start; after != last; {
		batch, err := s.ReadSession(ctx, id, after, 0)
		if err != nil {
			return "", nil, err
		}
		if len(batch) == 0 {
			break
		}
		for _, event := range batch {
			// Expiry and replacement can remove the exact upper bound.
			if later(event.ID, last) {
				return last, newest, nil
			}
			switch event.Type {
			case SessionContext, SessionTitle, SessionSandbox, SessionResources:
				newest[event.Type] = event
			}
			after = event.ID
			if after == last {
				break
			}
		}
	}
	return last, newest, nil
}

func later(id, bound string) bool {
	a, x, _ := strings.Cut(id, "-")
	b, y, _ := strings.Cut(bound, "-")
	if a != b {
		return len(a) > len(b) || len(a) == len(b) && a > b
	}
	return len(x) > len(y) || len(x) == len(y) && x > y
}
