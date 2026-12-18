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
			if err := log.Publish(ctx, id, writer, out, time.Hour); err != nil {
				t.Fatal(err)
			}
			if ok, err := log.Renew(ctx, id, writer, time.Hour); !ok || err != nil {
				t.Fatal(ok, err)
			}
			if _, err := log.Read(ctx, id, events.Start, 0); err != nil {
				t.Fatal(err)
			}
			if err := log.AppendSession(ctx, session, events.SessionResources, "{}", time.Minute); err != nil {
				t.Fatal(err)
			}
			sessionAt := deadline(sessionKey)
			if deadline(key) != at {
				t.Fatal("a retry, lease renewal, read or session event extended the turn")
			}
			if err := log.AppendSession(ctx, session, events.SessionContext, "{}", time.Hour); err != nil {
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
			if err := log.AppendSession(ctx, session, events.SessionSandbox, "{}", time.Hour); err == nil || deadline(sessionKey) != before {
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
