package driver

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

func TestReplayByteLimit(t *testing.T) {
	block := make([]byte, (1<<20)-len("hidden"))
	for _, name := range []string{"finished", "failed", "hidden"} {
		for _, extra := range []int{0, 1} {
			var sent uint64
			// What is repeated of the saved history counts once.
			saved := store.TurnCheckpoint{RecordedSeq: 2, GeneratedBytes: 2 << 20}
			receive := limitedOutput(saved, func(e sandbox.Event) error { sent = e.Seq; return nil })
			const last = store.MaxTurnBytes >> 20
			for seq := uint64(1); seq < last; seq++ {
				if err := receive(sandbox.Event{Seq: seq, Name: "hidden", Data: block}); err != nil {
					t.Fatal(seq, err)
				}
			}
			err := receive(sandbox.Event{Seq: last, Name: name, Data: make([]byte, (1<<20)-len(name)+extra)})
			if name == "hidden" || extra != 0 {
				if !errors.Is(err, errOutputLimit) || sent != last-1 {
					t.Fatal(name, extra, sent, err)
				}
			} else if err != nil || sent != last {
				t.Fatal(name, sent, err)
			}
		}
	}
}

// Count both calls into the reader's callback and completed sends. A full
// stream can hold one more parsed event, but cannot read the following one.
func TestStreamReadAhead(t *testing.T) {
	for _, tc := range []struct {
		name, kind   string
		size, queued int
	}{
		{"count", "tool.call", 64, 64},
		{"bytes", "tool.update", 16 << 10, 4},
		{"message", "message.delta", 64, 1},
		{"exact", "tool.call", 64 << 10, 1},
		{"oversized", "tool.update", 128 << 10, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				data := `{"text":"` + strings.Repeat("x", tc.size-len(tc.kind)-len(`{"text":""}`)) + `"}`
				var parsed, sent int
				c := connection{stream: readStream(t.Context(), func(_ context.Context, send func(sandbox.Event) error) error {
					for range tc.queued + 4 {
						parsed++
						if err := send(packet(uint64(parsed), tc.kind, data)); err != nil {
							return err
						}
						sent++
					}
					return nil
				})}
				check := func(want int) {
					t.Helper()
					synctest.Wait()
					if sent != want || parsed != want+1 {
						t.Fatalf("parsed %d, sent %d, want %d and %d", parsed, sent, want+1, want)
					}
				}
				check(tc.queued)
				if err := c.wait(t.Context(), &follower{}, nil, time.Time{}); err != nil || c.next.Seq != 1 {
					t.Fatal(c.next.Seq, err)
				}
				if tc.queued == 64 {
					check(tc.queued + 1) // Receiving freed a slot, but still holds the bytes.
				} else {
					check(tc.queued)
				}
				c.stream.release(c.next)
				c.next = sandbox.Event{}
				check(tc.queued + 1)
				if err := c.stream.close(); !errors.Is(err, context.Canceled) {
					t.Fatalf("blocked producer: %v", err)
				}
			})
		})
	}
}

type blockedPublication struct {
	events.Log
	resume chan struct{}
}

func (l blockedPublication) Publish(context.Context, uuid.UUID, uuid.UUID, events.Output, time.Duration) error {
	<-l.resume
	return nil
}

func TestStreamBackpressureDuringPublication(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var parsed int
		c := connection{recording: &turnRecorder{
			owner: &run{}, current: assembly{record: turnrecord.New()}, interval: time.Second,
		}}
		c.stream = readStream(t.Context(), func(_ context.Context, send func(sandbox.Event) error) error {
			for range 4 {
				parsed++
				if err := send(packet(uint64(parsed), "plan.update", `{"entries":[]}`)); err != nil {
					return err
				}
			}
			return nil
		})
		defer c.disconnect()
		if err := c.wait(t.Context(), &follower{}, nil, time.Time{}); err != nil {
			t.Fatal(err)
		}
		log := blockedPublication{resume: make(chan struct{})}
		d := &Driver{events: events.New(log, time.Minute)}
		done := make(chan error, 1)
		go func() {
			_, err := d.apply(t.Context(), &c)
			done <- err
		}()
		synctest.Wait()
		blocked := parsed
		close(log.resume)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if blocked != 2 || parsed != 3 {
			t.Fatalf("parsed %d while publishing and %d after, want 2 and 3", blocked, parsed)
		}
	})
}

func TestStreamQueuedBeforeClose(t *testing.T) {
	for _, end := range []error{nil, sandbox.ErrInvalidEvent} {
		synctest.Test(t, func(t *testing.T) {
			c := connection{stream: readStream(t.Context(), func(_ context.Context, send func(sandbox.Event) error) error {
				for seq := uint64(1); seq <= 3; seq++ {
					if err := send(packet(seq, "tool.call", `{"id":"a"}`)); err != nil {
						return err
					}
				}
				return end
			})}
			synctest.Wait()
			wait := func() error { return c.wait(t.Context(), &follower{}, nil, time.Time{}) }
			for seq := uint64(1); seq <= 3; seq++ {
				if err := wait(); err != nil || c.next.Seq != seq {
					t.Fatalf("before close: event %d, want %d, error %v", c.next.Seq, seq, err)
				}
				c.stream.release(c.next)
				c.next = sandbox.Event{}
			}
			want := end
			if end == nil {
				want = errDisconnected
			}
			if err := wait(); !errors.Is(err, want) || c.next.Seq != 0 {
				t.Fatalf("after queue: event %d, error %v, want %v", c.next.Seq, err, want)
			}
		})
	}
}

func TestStreamAnswerBeforeNextBatch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := connection{stream: readStream(t.Context(), func(_ context.Context, send func(sandbox.Event) error) error {
			for seq := uint64(1); seq <= 100; seq++ {
				if err := send(packet(seq, "tool.call", `{"id":"t"}`)); err != nil {
					return err
				}
			}
			return nil
		})}
		defer c.disconnect()
		synctest.Wait()
		f := &follower{answers: make(chan struct{}, 1)}
		poke(f.answers)
		if err := c.wait(t.Context(), f, nil, time.Time{}); err != nil || !c.input || c.next.Seq != 0 {
			t.Fatal("started another batch before checking the pending answer", err)
		}
		c.input = false
		if err := c.wait(t.Context(), f, nil, time.Time{}); err != nil || c.next.Seq != 1 {
			t.Fatal("lost the first event after the answer", err)
		}
	})
}
