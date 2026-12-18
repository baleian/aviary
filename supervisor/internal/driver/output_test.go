package driver

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/events/eventstest"
	"aviary/supervisor/internal/events/resp"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

// Expiry while waiting leaves the question in PostgreSQL. A new follower
// verifies the saved range and publishes only the suffix.
func TestRecordingOutputExpiry(t *testing.T) {
	for _, backend := range []string{"memory", "redis", "valkey"} {
		t.Run(backend, func(t *testing.T) {
			t.Parallel()
			i := install(t, func(c *Config) { c.Sweep = time.Minute })
			var log events.Log = i.log
			if backend != "memory" {
				client, err := resp.Open(eventstest.URL(t, backend))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(client.Close)
				log = client
			}
			streams := events.New(log, 400*time.Millisecond)
			d, r := i.follow(log)
			runner := d.sandboxes.Runner(r.turn.Sandbox)
			if _, err := runner.Activate(ctx, r.execution()); err != nil {
				t.Fatal(err)
			}
			given := i.service.Turn(t)
			c := openRecording(t, d, r, runner, streams.Retention())
			id, writer := r.turn.ID, r.follower.id
			publish := func(change recordChange, prev, seq uint64) {
				t.Helper()
				out := change.output
				if out == nil || out.Prev != prev || out.Seq != seq {
					t.Fatal("wrong output", out)
				}
				if err := streams.Publish(ctx, id, writer, *out); err != nil {
					t.Fatal(err)
				}
			}
			given.Tell("started", started)
			given.Tell("resources.update", map[string]int{"used": 1})
			given.Tell("approval.requested", asks)
			publish(readRecording(t, c, r), 0, 1)
			if change := readRecording(t, c, r); change.output != nil {
				t.Fatal("published a session report")
			}
			publish(readRecording(t, c, r), 1, 3)
			if got, err := streams.Read(ctx, id, events.Start, 0); err != nil || len(got) != 2 || got[0].Type != events.TurnStarted || got[0].Data != "{}" {
				t.Fatal(got, err)
			}
			saved := checkpoint(t, i, r, 3, 3)
			c.disconnect()
			i.eventually("the unanswered turn stream expires", func() bool {
				if err := streams.TellResources(ctx, r.turn.SessionID, events.ResourcesTold{}); err != nil {
					t.Fatal(err)
				}
				tail, err := streams.Tail(ctx, id)
				return err == nil && tail == events.Start
			})
			s := checkpoint(t, i, r, 3, 3)
			if s.Checkpoint != saved.Checkpoint || len(s.Requests) != 1 || !s.Requests[0].Waiting() || s.Clock.Waiting == nil || s.Turn.RecordIncomplete {
				t.Fatal("expiry affected the stored question")
			}
			acceptOption(t, i, r, "1")
			if err := log.Leave(ctx, id, writer); err != nil {
				t.Fatal(err)
			}
			next := i.driverWithLog(log)
			owner := i.claim(next, id)
			if _, err := runner.Adopt(ctx, owner.execution()); err != nil {
				t.Fatal(err)
			}
			given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
			given.Tell("finished", map[string]string{"stop_reason": "end_turn"})
			c = openRecording(t, next, owner, runner, streams.Retention())
			for range 3 {
				if change := readRecording(t, c, owner); !change.replayed || change.output != nil {
					t.Fatal("republished a stored event")
				}
			}
			resolution := readRecording(t, c, owner)
			if resolution.output == nil || !resolution.output.PrevSaved {
				t.Fatal("missing durable predecessor")
			}
			if err := streams.Publish(ctx, id, writer, *resolution.output); !errors.Is(err, events.ErrLeaseLost) {
				t.Fatal("published under old lease", err)
			}
			writer = owner.follower.id
			publish(resolution, 3, 4)
			end := readRecording(t, c, owner)
			if end.ended == nil || end.output != nil {
				t.Fatal("expected committed outcome")
			}
			if err := streams.PublishLast(ctx, *end.ended, writer, c.recording.current.output, ""); err != nil {
				t.Fatal(err)
			}
			got, err := streams.Read(ctx, id, events.OutputID(3), 0)
			if err != nil || len(got) != 2 || got[0].ID != "4-0" || got[0].Prev != "3" || got[1].ID != "4-1" || got[1].Type != events.TurnCompleted {
				t.Fatal(got, err)
			}
			i.eventually("the final notice expires", func() bool {
				tail, err := streams.Tail(ctx, id)
				return err == nil && tail == events.Start
			})
			final := checkpoint(t, i, owner, 5, 4)
			if final.Turn.State != store.TurnCompleted || final.Turn.RecordIncomplete || !final.Requests[0].Resolved || !strings.Contains(string(final.Items[0].Item), "answer-1") || i.service.Activations() != 1 {
				t.Fatalf("lost confirmation or reactivated: %+v", final)
			}
		})
	}
}

type missedOutput struct {
	events.Log
	attempts []uint64
}

func (l *missedOutput) Publish(ctx context.Context, id, writer uuid.UUID, out events.Output, ttl time.Duration) error {
	l.attempts = append(l.attempts, out.Seq)
	if out.Seq == 3 {
		return errors.New("unavailable")
	}
	return l.Log.Publish(ctx, id, writer, out, ttl)
}

func TestMissedOutputUsesNormalCheckpoints(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	log := &missedOutput{Log: i.log}
	d.events = events.New(log, time.Minute)
	for _, event := range []sandbox.Event{
		packet(1, "started", "{}"),
		packet(2, "message.delta", `{"text":"a"}`),
		packet(3, "message.delta", `{"text":"b"}`),
		packet(4, "message.delta", `{"text":"c"}`),
	} {
		if ended, err := d.consume(ctx, c.recording, event); err != nil || ended != nil {
			t.Fatal(ended, err)
		}
	}
	checkpoint(t, i, r, 2, 2)
	if len(log.attempts) != 3 {
		t.Fatal(log.attempts)
	}
	if err := c.recording.flush(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := d.consume(ctx, c.recording, packet(5, "message.delta", `{"text":"d"}`)); err != nil {
		t.Fatal(err)
	}
	batch, err := d.events.Read(ctx, r.turn.ID, events.OutputID(2), 0)
	if err != nil || len(batch) != 1 || batch[0].Prev != "4" || batch[0].ID != "5-0" {
		t.Fatal(batch, err)
	}
	ended, err := d.consume(ctx, c.recording, packet(6, "finished", `{"stop_reason":"end_turn"}`))
	if err != nil || ended == nil || ended.RecordIncomplete || i.items(r.turn.ID) != `[{"text":"abcd","type":"message"}]` {
		t.Fatal(ended, err, i.items(r.turn.ID))
	}
}
