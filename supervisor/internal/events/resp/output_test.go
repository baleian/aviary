package resp_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/valkey-io/valkey-go"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/events/eventstest"
)

func TestStreamKeys(t *testing.T) {
	for _, scheme := range []string{"redis", "valkey"} {
		t.Run(scheme, func(t *testing.T) {
			t.Parallel()
			log := connect(t, scheme)
			options, err := valkey.ParseURL(eventstest.URL(t, scheme))
			if err != nil {
				t.Fatal(err)
			}
			options.DisableCache = true
			client, err := valkey.NewClient(options)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(client.Close)
			id, writer, session := uuid.New(), uuid.New(), uuid.New()
			key := "turn:" + id.String()
			sessionKey := "turn:" + session.String()
			deadline := func(key string) int64 {
				t.Helper()
				at, err := client.Do(ctx, client.B().Arbitrary("PEXPIRETIME").Keys(key).Build()).AsInt64()
				if err != nil || at <= 0 {
					t.Fatalf("expiry of %s = %d, %v", key, at, err)
				}
				return at
			}
			if ok, err := log.Follow(ctx, id, writer, time.Minute); !ok || err != nil {
				t.Fatal(ok, err)
			}
			out := events.Output{Seq: 1, Type: events.TurnStarted, Data: "{}"}
			if err := log.Publish(ctx, id, writer, out, time.Minute); err != nil {
				t.Fatal(err)
			}
			at := deadline(key)
			streams := events.New(log, time.Minute)
			page := map[uuid.UUID]uint64{id: 0, session: 0}
			if _, err := streams.ReadTails(ctx, page, 1024); err != nil {
				t.Fatal(err)
			}
			if err := log.Publish(ctx, id, writer, out, time.Hour); err != nil {
				t.Fatal(err)
			}
			if ok, err := log.Renew(ctx, id, writer, time.Hour); !ok || err != nil {
				t.Fatal(ok, err)
			}
			if _, err := log.Read(ctx, id, events.Start, 0); err != nil {
				t.Fatal(err)
			}
			if err := log.AppendSession(ctx, session, events.SessionResources, "{}", true, time.Minute); err != nil {
				t.Fatal(err)
			}
			sessionAt := deadline(sessionKey)
			if deadline(key) != at {
				t.Fatal("a retry, lease renewal, read or session event extended the turn")
			}
			if err := log.AppendSession(ctx, session, events.SessionContext, "{}", true, time.Hour); err != nil {
				t.Fatal(err)
			}
			if deadline(sessionKey) <= sessionAt {
				t.Fatal("session did not renew")
			}
			if err := log.Publish(ctx, id, writer, events.Output{Seq: 1, Prev: 1, Type: events.TurnCompleted, Data: "{}"}, time.Hour); err != nil {
				t.Fatal(err)
			}
			if deadline(key) <= at {
				t.Fatal("final notice did not renew")
			}
			if n, err := client.Do(ctx, client.B().Exists().Key("{"+key+"}:received").Build()).AsInt64(); err != nil || n != 0 {
				t.Fatal("extra cursor", n, err)
			}
			if err := client.Do(ctx, client.B().Set().Key(sessionKey).Value("not a stream").Px(time.Minute).Build()).Error(); err != nil {
				t.Fatal(err)
			}
			before := deadline(sessionKey)
			page[id] = 2
			if tails, err := streams.ReadTails(ctx, page, 1024); err == nil || tails != nil {
				t.Fatal("returned a partial page for a failed read", tails, err)
			}
			if err := log.AppendSession(ctx, session, events.SessionSandbox, "{}", true, time.Hour); err == nil || deadline(sessionKey) != before {
				t.Fatal("modified the wrong type")
			}
			// An unexpected persistent stream is visible to the caller.
			if err := client.Do(ctx, client.B().Persist().Key(key).Build()).Error(); err != nil {
				t.Fatal(err)
			}
			defer client.Do(ctx, client.B().Del().Key(key).Build())
			if err := log.Publish(ctx, id, writer, out, time.Minute); !errors.Is(err, events.ErrPersistent) {
				t.Fatal("silent missing expiry", err)
			}
		})
	}
}

func TestOutputTails(t *testing.T) {
	for _, scheme := range []string{"redis", "valkey"} {
		t.Run(scheme, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			log := connect(t, scheme)
			streams := events.New(log, time.Minute)
			id, writer, empty := uuid.New(), uuid.New(), uuid.New()
			if ok, err := log.Follow(ctx, id, writer, time.Minute); !ok || err != nil {
				t.Fatal(ok, err)
			}
			for _, out := range []events.Output{
				{Seq: 2, Type: events.TurnStarted},
				{Seq: 5, Prev: 2, Type: "message.delta", Data: "abc", Begins: true},
				{Seq: 9, Prev: 5, Type: "message.delta", Data: "def"},
			} {
				if err := streams.Publish(ctx, id, writer, out); err != nil {
					t.Fatal(err)
				}
			}
			after := map[uuid.UUID]uint64{id: 2, empty: 0}
			tails, err := streams.ReadTails(ctx, after, 6)
			if err != nil || len(tails) != 2 || tails[empty].Through != 0 || len(tails[empty].Events) != 0 {
				t.Fatal(tails, err)
			}
			got := tails[id]
			if got.Through != 9 || len(got.Events) != 2 || !got.Events[0].Begins || got.Events[1].Begins || got.Events[0].Data != "abc" || got.Events[1].Data != "def" {
				t.Fatal(got)
			}
			if tails, err := streams.ReadTails(ctx, after, 5); err != nil || tails[id].Through != 9 || len(tails[id].Events) != 0 {
				t.Fatal("oversized suffix lost its bound or returned partial events", tails, err)
			}
			after[id] = 9
			if tails, err := streams.ReadTails(ctx, after, 6); err != nil || len(tails[id].Events) != 0 {
				t.Fatal(tails, err)
			}
			last := events.Output{Seq: 9, Prev: 9, Type: events.TurnCompleted}
			if err := log.Publish(ctx, id, writer, last, time.Minute); err != nil {
				t.Fatal(err)
			}
			if _, err := streams.ReadTails(ctx, after, 6); !errors.Is(err, events.ErrGap) {
				t.Fatal("missed a final notice at the saved position", err)
			}
		})
	}
}
