package eventstest

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/store"
)

// Independent clients share the stream, but only the current follower writes.
func streams(t *testing.T, open func(*testing.T) events.Log) {
	t.Run("linked outputs", func(t *testing.T) {
		t.Parallel()
		log := open(t)
		other := open(t)
		id, a, b := uuid.New(), uuid.New(), uuid.New()
		first := events.Output{Seq: 1, Type: events.TurnStarted, Data: "{}"}
		next := events.Output{Seq: 4, Prev: 1, Type: "message.delta", Data: `{"text":"hi"}`}
		publish := func(log events.Log, writer uuid.UUID, o events.Output, want error) {
			t.Helper()
			if err := log.Publish(ctx, id, writer, o, time.Minute); !errors.Is(err, want) {
				t.Fatalf("publish %+v = %v, want %v", o, err, want)
			}
		}
		publish(log, a, first, events.ErrLeaseLost)
		follow(t, log, id, a)
		publish(other, b, first, events.ErrLeaseLost)
		for _, kind := range []string{"turn.rewound", "approval.answered", "surface.replied", "context.update", "resources.update", "unknown"} {
			publish(log, a, events.Output{Seq: 1, Type: kind, Data: "{}"}, events.ErrConflict)
		}
		publish(log, a, next, events.ErrGap)
		publish(log, a, first, nil)
		publish(log, a, events.Output{Seq: 2, Prev: 2, Type: "message.delta"}, events.ErrGap)
		publish(log, a, events.Output{Seq: 3, Prev: 2, Type: "message.delta"}, events.ErrGap)
		publish(log, a, next, nil)
		publish(log, a, first, nil)
		publish(log, a, next, nil)
		changed := next
		changed.Data = "other"
		publish(log, a, changed, events.ErrConflict)
		publish(log, a, events.Output{Seq: 3, Prev: 1, Type: "message.delta"}, events.ErrGap)
		publish(log, a, events.Output{Seq: 6, Prev: 1, PrevSaved: true, Type: "message.delta"}, events.ErrGap)
		if err := log.Leave(ctx, id, a); err != nil {
			t.Fatal(err)
		}
		follow(t, other, id, b)
		last := events.Output{Seq: 4, Prev: 4, Type: events.TurnCompleted, Data: "{}"}
		publish(log, a, last, events.ErrLeaseLost)
		publish(other, b, last, nil)
		publish(other, b, last, nil)
		publish(other, b, events.Output{Seq: 9, Prev: 8, PrevSaved: true, Type: "message.delta"}, events.ErrGap)
		got := all(t, log, id)
		if len(got) != 3 || got[0].ID != "1-0" || got[1].ID != "4-0" || got[2].ID != "4-1" || got[1].Data != next.Data {
			t.Fatalf("stored %+v", got)
		}
		var prev uint64
		for _, e := range got {
			seq, err := e.SequenceAfter(prev)
			if err != nil {
				t.Fatal(e, err)
			}
			prev = seq
		}
		if tail, err := other.Tail(ctx, id); err != nil || tail != "4-1" {
			t.Fatal(tail, err)
		}
		if suffix, err := other.Read(ctx, id, events.OutputID(4), time.Second); err != nil || !slices.Equal(suffix, got[2:]) {
			t.Fatal(suffix, err)
		}

	})

	t.Run("empty final and invalid lifetime", func(t *testing.T) {
		t.Parallel()
		log, id, writer := open(t), uuid.New(), uuid.New()
		follow(t, log, id, writer)
		turn := store.Turn{ID: id, State: store.TurnExpired}
		if err := events.New(log, time.Second).PublishLast(ctx, turn, writer, 0, ""); !errors.Is(err, events.ErrConflict) {
			t.Fatal(err)
		}
		ended := time.Now()
		turn.EndedAt = &ended
		for _, ttl := range []time.Duration{-time.Second, 0, time.Microsecond} {
			s := events.New(log, ttl)
			if err := s.PublishLast(ctx, turn, writer, 0, ""); !errors.Is(err, events.ErrTTL) {
				t.Fatal(ttl, err)
			}
			if err := s.TellContext(ctx, id, events.ContextTold{}); !errors.Is(err, events.ErrTTL) {
				t.Fatal(ttl, err)
			}
		}
		if tail, err := log.Tail(ctx, id); err != nil || tail != events.Start {
			t.Fatal("invalid write left a key", tail, err)
		}
		if err := events.New(log, time.Minute).PublishLast(ctx, turn, writer, 0, ""); err != nil {
			t.Fatal(err)
		}
		if got := all(t, log, id); len(got) != 1 || got[0].ID != "0-1" || got[0].Prev != "0" || got[0].Type != events.TurnExpired {
			t.Fatal(got)
		}
	})

	t.Run("durable predecessor and exact sequence", func(t *testing.T) {
		t.Parallel()
		log, id, writer := open(t), uuid.New(), uuid.New()
		follow(t, log, id, writer)
		const n = 1 << 53
		for _, o := range []events.Output{
			{Seq: 1, Type: events.TurnStarted, Data: "{}"},
			{Seq: n, Prev: n - 1, PrevSaved: true, Type: "plan.update", Data: "{}"},
			{Seq: n + 1, Prev: n, Type: "plan.update", Data: "{}"},
			{Seq: math.MaxInt64, Prev: n + 1, Type: "plan.update", Data: "{}"},
		} {
			if err := log.Publish(ctx, id, writer, o, time.Minute); err != nil {
				t.Fatal(err)
			}
		}
		got := all(t, log, id)
		if len(got) != 4 {
			t.Fatal(got)
		}
		if _, err := got[1].SequenceAfter(1); !errors.Is(err, events.ErrGap) {
			t.Fatal("reader skipped missing output", err)
		}
		if seq, err := got[1].SequenceAfter(n - 1); err != nil || seq != n {
			t.Fatal(seq, err)
		}
		if rest, err := log.Read(ctx, id, events.OutputID(n), 0); err != nil || !slices.Equal(rest, got[2:]) {
			t.Fatal(rest, err)
		}
	})

	t.Run("expired lease", func(t *testing.T) {
		t.Parallel()
		log, id, writer := open(t), uuid.New(), uuid.New()
		if ok, err := log.Follow(ctx, id, writer, 50*time.Millisecond); err != nil || !ok {
			t.Fatal(ok, err)
		}
		time.Sleep(150 * time.Millisecond)
		if err := log.Publish(ctx, id, writer, events.Output{Seq: 1, Type: events.TurnStarted, Data: "{}"}, time.Hour); !errors.Is(err, events.ErrLeaseLost) {
			t.Fatal(err)
		}
		if tail, err := log.Tail(ctx, id); err != nil || tail != events.Start {
			t.Fatal(tail, err)
		}
	})

	t.Run("concurrent retries", func(t *testing.T) {
		t.Parallel()
		log, id, writer := open(t), uuid.New(), uuid.New()
		follow(t, log, id, writer)
		var group sync.WaitGroup
		for range 3 {
			client := open(t)
			group.Go(func() {
				for seq := uint64(1); seq <= 120; seq++ {
					o := events.Output{Seq: seq, Prev: seq - 1, Type: "message.delta", Data: `{"text":"x"}`}
					if err := client.Publish(ctx, id, writer, o, time.Minute); err != nil {
						t.Errorf("write %d: %v", seq, err)
						return
					}
				}
			})
		}
		group.Wait()
		got := all(t, log, id)
		if len(got) != 120 {
			t.Fatal(len(got))
		}
		for i, e := range got {
			if seq, err := e.SequenceAfter(uint64(i)); err != nil || seq != uint64(i+1) {
				t.Fatal(e, err)
			}
		}
	})
	t.Run("outputs that need not be kept", func(t *testing.T) {
		t.Parallel()
		log, id, writer := open(t), uuid.New(), uuid.New()
		follow(t, log, id, writer)
		out := events.Output{Type: "message.delta", Data: strings.Repeat("x", 8<<10)}
		for out.Seq = 1; out.Seq <= 40; out.Seq++ {
			out.Prev, out.Keep = out.Seq-1, 0
			if out.Seq > 20 {
				out.Keep = out.Seq - 9
			}
			if err := log.Publish(ctx, id, writer, out, time.Minute); err != nil {
				t.Fatal(err)
			}
		}
		got := all(t, log, id)
		if len(got) < 10 || len(got) > 20 || got[len(got)-1].ID != "40-0" {
			t.Fatalf("kept %d outputs, want the last ten and few more", len(got))
		}
		for i, e := range got[1:] {
			if _, err := e.SequenceAfter(uint64(40 - len(got) + 1 + i)); err != nil {
				t.Fatal("a gap within what is kept", e.ID, e.Prev)
			}
		}
		// A reader finds out that it fell behind.
		if behind, err := log.Read(ctx, id, events.OutputID(5), 0); err != nil || len(behind) == 0 {
			t.Fatal(behind, err)
		} else if _, err := behind[0].SequenceAfter(5); !errors.Is(err, events.ErrGap) {
			t.Fatal("missed the gap", behind[0].ID, err)
		}
		// The newest one can still be told again.
		out.Seq, out.Prev = 40, 39
		if err := log.Publish(ctx, id, writer, out, time.Minute); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("only the newest of what is told again", func(t *testing.T) {
		t.Parallel()
		log, session := open(t), uuid.New()
		s := events.New(log, time.Minute)
		tell := func(err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
		}
		tell(s.TellTitle(ctx, session, events.TitleTold{Title: "first"}))
		tell(s.TellContext(ctx, session, events.ContextTold{Used: 1}))
		seen, err := log.Tail(ctx, session)
		tell(err)
		tell(s.TellContext(ctx, session, events.ContextTold{Used: 2}))
		tell(s.TellSession(ctx, session, events.SessionTold{Seq: 1}))
		tell(s.TellSession(ctx, session, events.SessionTold{Seq: 2}))
		for n := range 100 {
			var told events.ResourcesTold
			told.Memory.Used = uint64(n)
			tell(s.TellResources(ctx, session, told))
		}
		tell(s.TellTitle(ctx, session, events.TitleTold{Title: "second"}))
		var kinds []string
		for _, e := range all(t, log, session) {
			kinds = append(kinds, e.Type)
		}
		if want := []string{events.SessionContext, events.SessionTurn, events.SessionTurn, events.SessionResources, events.SessionTitle}; !slices.Equal(kinds, want) {
			t.Fatalf("kept %q, want %q", kinds, want)
		}
		// The place of a reader does not depend on the event that it saw last.
		if next, err := s.ReadSession(ctx, session, seen, 0); err != nil || len(next) != 5 || !strings.Contains(next[0].Data, "2") {
			t.Fatal(next, err)
		}
		_, newest, err := s.SessionSnapshot(ctx, session)
		if err != nil || len(newest) != 3 || !strings.Contains(newest[events.SessionTitle].Data, "second") ||
			!strings.Contains(newest[events.SessionContext].Data, "2") || !strings.Contains(newest[events.SessionResources].Data, "99") {
			t.Fatal(newest, err)
		}
	})
	t.Run("expiry", func(t *testing.T) { expiry(t, open) })
}

func follow(t *testing.T, log events.Log, id, writer uuid.UUID) {
	t.Helper()
	if ok, err := log.Follow(ctx, id, writer, time.Minute); err != nil || !ok {
		t.Fatal(ok, err)
	}
}

// Use a much longer TTL on retries to distinguish an accidental refresh
// from scheduling jitter. Reading and renewing the lease must not refresh it.
func expiry(t *testing.T, open func(*testing.T) events.Log) {
	t.Parallel()
	log, reader := open(t), open(t)
	id, writer, session := uuid.New(), uuid.New(), uuid.New()
	follow(t, log, id, writer)
	first := events.Output{Seq: 3, Type: events.TurnStarted, Data: "{}"}
	const short = 400 * time.Millisecond
	if err := log.Publish(ctx, id, writer, first, short); err != nil {
		t.Fatal(err)
	}
	s := events.New(log, short)
	if err := s.TellSession(ctx, session, events.SessionTold{Turn: id}); err != nil {
		t.Fatal(err)
	}
	head, err := reader.Tail(ctx, session)
	if err != nil || head == events.Start {
		t.Fatal(head, err)
	}
	if err := reader.Publish(ctx, id, writer, first, time.Hour); err != nil {
		t.Fatal(err)
	}
	if ok, err := reader.Renew(ctx, id, writer, time.Minute); err != nil || !ok {
		t.Fatal(ok, err)
	}
	long := events.New(log, time.Minute)
	if err := long.TellResources(ctx, session, events.ResourcesTold{}); err != nil {
		t.Fatal(err)
	}
	WaitEmpty(t, reader, id)
	if batch, err := long.ReadSession(ctx, session, head, 0); err != nil || len(batch) != 1 || batch[0].Type != events.SessionResources || batch[0].Prev != "" {
		t.Fatal(batch, err)
	}
	if err := s.TellContext(ctx, session, events.ContextTold{}); err != nil {
		t.Fatal(err)
	}
	// A reader can resume from the database's V after an entire stream expired.
	next := events.Output{Seq: 9, Prev: 3, PrevSaved: true, Type: "approval.requested", Data: "{}"}
	if err := s.Publish(ctx, id, writer, next); err != nil {
		t.Fatal(err)
	}
	if batch, err := reader.Read(ctx, id, "3-0", time.Second); err != nil || len(batch) != 1 || batch[0].ID != "9-0" || batch[0].Prev != "3" {
		t.Fatal(batch, err)
	}
	ended := time.Now()
	turn := store.Turn{ID: id, State: store.TurnCancelled, EndedAt: &ended}
	if err := s.PublishLast(ctx, turn, writer, 9, ""); err != nil {
		t.Fatal(err)
	}
	if err := long.PublishLast(ctx, turn, writer, 9, ""); err != nil {
		t.Fatal(err)
	}
	WaitEmpty(t, reader, id)
	WaitEmpty(t, reader, session)
}

// WaitEmpty waits until a stream expires in both Tail and Read.
func WaitEmpty(t *testing.T, log events.Log, id uuid.UUID) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	for {
		tail, err := log.Tail(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		got, err := log.Read(ctx, id, events.Start, 0)
		if err != nil {
			t.Fatal(err)
		}
		if tail == events.Start && len(got) == 0 {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal("stream did not expire", tail)
		case <-time.After(20 * time.Millisecond):
		}
	}
}
