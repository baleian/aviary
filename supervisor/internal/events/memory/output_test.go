package memory

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
)

func TestStreamLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		log := New()
		id, writer := uuid.New(), uuid.New()
		if ok, err := log.Follow(ctx, id, writer, time.Hour); err != nil || !ok {
			t.Fatal(ok, err)
		}
		first := events.Output{Seq: 3, Type: events.TurnStarted, Data: "{}"}
		if err := log.Publish(ctx, id, writer, first, time.Minute); err != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * time.Second)
		next := events.Output{Seq: 6, Prev: 3, Type: "message.delta", Data: `{"text":"hi"}`}
		if err := log.Publish(ctx, id, writer, next, time.Minute); err != nil {
			t.Fatal(err)
		}
		time.Sleep(31 * time.Second)
		if tail, err := log.Tail(ctx, id); err != nil || tail != "6-0" {
			t.Fatal("stale timer removed a newer output", tail, err)
		}
		if err := log.Publish(ctx, id, writer, next, time.Hour); err != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * time.Second)
		synctest.Wait()
		if len(log.turns) != 0 {
			t.Fatal("expired stream retained")
		}
		for range 10 {
			if got, err := log.Read(ctx, uuid.New(), events.Start, time.Millisecond); err != nil || len(got) != 0 {
				t.Fatal(got, err)
			}
		}
		if len(log.turns) != 0 || len(log.waiting) != 0 {
			t.Fatal("reads leaked stream state")
		}
		// A fresh log has neither the stream nor a lease.
		log = New()
		next.PrevSaved = true
		if err := log.Publish(ctx, id, writer, next, time.Minute); !errors.Is(err, events.ErrLeaseLost) {
			t.Fatal(err)
		}
		owner := uuid.New()
		if ok, err := log.Follow(ctx, id, owner, time.Second); err != nil || !ok {
			t.Fatal(ok, err)
		}
		if err := log.Publish(ctx, id, owner, next, time.Minute); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Second)
		if err := log.Publish(ctx, id, owner, next, time.Hour); !errors.Is(err, events.ErrLeaseLost) {
			t.Fatal("expired lease", err)
		}
		time.Sleep(24 * time.Hour)
		if got, err := log.Read(ctx, id, events.Start, 0); err != nil || len(got) != 0 {
			t.Fatal(got, err)
		}
	})
}
