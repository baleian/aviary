// Package eventstest is a conformance test suite for implementations of
// events.Log, which the tests of each run against a log of its kind.
package eventstest

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
)

var ctx = context.Background()

// URL returns the URL of the test event log for the scheme, which
// `make test-supervisor` starts. Tests share it, kept apart by the IDs of
// their turns.
func URL(t testing.TB, scheme string) string {
	t.Helper()
	variable := "AVIARY_TEST_" + strings.ToUpper(scheme) + "_URL"
	address := os.Getenv(variable)
	if address == "" {
		// Fail rather than skip, since a skipped test looks like a pass.
		t.Fatalf("%s is not set: run the tests with `make test-supervisor`", variable)
	}
	return address
}

// all returns the events of the turn that the log holds.
func all(t *testing.T, log events.Log, turn uuid.UUID) []events.Event {
	t.Helper()
	var all []events.Event
	after := events.Start
	for {
		batch, err := log.Read(ctx, turn, after, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(batch) == 0 {
			return all
		}
		all = append(all, batch...)
		after = batch[len(batch)-1].ID
	}
}

// words returns the event data {"text":"w<i> "} for each i from from to to.
func words(from, to int) []string {
	var words []string
	for i := from; i <= to; i++ {
		words = append(words, fmt.Sprintf(`{"text":"w%d "}`, i))
	}
	return words
}

// Run tests the log that open connects to. Each call of open returns a new
// connection to the same log, as each Supervisor of an installation has its
// own. The log may be shared with other tests, so each test uses its own
// turns.
func Run(t *testing.T, open func(t *testing.T) events.Log) {
	t.Run("streams", func(t *testing.T) { streams(t, open) })
	t.Run("a kept value lasts until its time", func(t *testing.T) {
		t.Parallel()
		log, name := open(t), uuid.NewString()
		if _, found, err := log.Kept(ctx, name); err != nil || found {
			t.Fatalf("Kept of a name that holds nothing = %t, %v", found, err)
		}
		for _, value := range []string{"first", "second"} {
			if err := log.Keep(ctx, name, value, time.Now().Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			if kept, found, err := log.Kept(ctx, name); err != nil || !found || kept != value {
				t.Errorf("Kept = %q, %t, %v, want %q", kept, found, err, value)
			}
		}
		if err := log.Keep(ctx, name, "past", time.Now().Add(-time.Second)); err != nil {
			t.Fatal(err)
		}
		if kept, found, err := log.Kept(ctx, name); err != nil || found {
			t.Errorf("Kept of a value whose time has passed = %q, %t, %v", kept, found, err)
		}
		if err := log.Keep(ctx, name, "soon", time.Now().Add(300*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Second)
		if kept, found, err := log.Kept(ctx, name); err != nil || found {
			t.Errorf("Kept after the value's time = %q, %t, %v", kept, found, err)
		}
	})
	t.Run("read resumes after an ID and waits for new events", func(t *testing.T) {
		t.Parallel()
		log, turn, said := open(t), uuid.New(), words(1, 2500)
		for _, word := range said {
			if err := log.AppendSession(ctx, turn, "message.delta", word, false, time.Hour); err != nil {
				t.Fatal(err)
			}
		}
		// Reading in batches returns all events in order, with or without
		// waiting.
		for _, wait := range []time.Duration{0, time.Millisecond} {
			var read []string
			after := events.Start
			for {
				batch, err := log.Read(ctx, turn, after, wait)
				if err != nil {
					t.Fatal(err)
				}
				if len(batch) == 0 {
					break
				}
				for _, event := range batch {
					read = append(read, event.Data)
				}
				after = batch[len(batch)-1].ID
			}
			if !slices.Equal(read, said) {
				t.Errorf("wait %s: read %d events, want %d", wait, len(read), len(said))
			}
		}
		last := all(t, log, turn)[len(said)-1].ID

		// A waiting reader gets the next event as soon as it is appended,
		// even through another connection.
		go func() {
			time.Sleep(50 * time.Millisecond)
			if err := open(t).AppendSession(ctx, turn, "turn.completed", "{}", false, time.Hour); err != nil {
				t.Error(err)
			}
		}()
		began := time.Now()
		batch, err := log.Read(ctx, turn, last, 10*time.Second)
		if err != nil || len(batch) != 1 || batch[0].Type != "turn.completed" || time.Since(began) > 5*time.Second {
			t.Errorf("waiting Read = %v after %s, %v; want turn.completed promptly", batch, time.Since(began), err)
		}

		// Without events, Read waits for the full duration, or returns at
		// once if wait is 0.
		began = time.Now()
		if batch, err := log.Read(ctx, uuid.New(), events.Start, 100*time.Millisecond); err != nil || len(batch) != 0 ||
			time.Since(began) < 100*time.Millisecond {
			t.Errorf("Read of a turn without events = %v after %s, %v; want nothing after the full wait", batch, time.Since(began), err)
		}
		began = time.Now()
		if batch, err := log.Read(ctx, uuid.New(), events.Start, 0); err != nil || len(batch) != 0 || time.Since(began) > 5*time.Second {
			t.Errorf("Read without wait = %v after %s, %v; want nothing at once", batch, time.Since(began), err)
		}
		// A wait shorter than a millisecond does not block indefinitely.
		short, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		began = time.Now()
		if batch, err := log.Read(short, uuid.New(), events.Start, time.Microsecond); err != nil || len(batch) != 0 || time.Since(began) > time.Second {
			t.Errorf("Read with a 1µs wait = %v after %s, %v; want nothing at once", batch, time.Since(began), err)
		}
	})

	t.Run("follow grants the lease to one follower at a time", func(t *testing.T) {
		t.Parallel()
		log, turn := open(t), uuid.New()
		one, other := uuid.New(), uuid.New()
		follows := func(log events.Log, follower uuid.UUID, lease time.Duration) bool {
			t.Helper()
			given, err := log.Follow(ctx, turn, follower, lease)
			if err != nil {
				t.Fatal(err)
			}
			return given
		}
		renew := func(follower uuid.UUID, lease time.Duration, want bool) {
			t.Helper()
			if held, err := log.Renew(ctx, turn, follower, lease); err != nil || held != want {
				t.Fatalf("Renew = %t, %v, want %t", held, err, want)
			}
		}
		renew(one, time.Minute, false)
		if !follows(log, one, time.Minute) {
			t.Fatal("Follow of an unfollowed turn = false")
		}
		// The holder renews the lease through any connection, and others are
		// refused.
		if !follows(open(t), one, time.Minute) {
			t.Error("holder could not renew the lease")
		}
		if follows(open(t), other, time.Minute) {
			t.Error("another follower got a held lease")
		}
		// Leases are per turn.
		if given, err := log.Follow(ctx, uuid.New(), other, time.Minute); err != nil || !given {
			t.Errorf("Follow of another turn = false, %v", err)
		}

		// Once a lease expires, another Supervisor gets the turn.
		renew(one, 20*time.Millisecond, true)
		time.Sleep(100 * time.Millisecond)
		renew(one, time.Minute, false)
		if !follows(open(t), other, time.Minute) {
			t.Error("expired lease was not granted to another follower")
		}
		if follows(log, one, time.Minute) {
			t.Error("former holder got the lease back")
		}
		renew(one, time.Minute, false)

		// Leave by a Supervisor that does not hold the lease does nothing.
		// Leave by the holder releases it at once.
		if err := open(t).Leave(ctx, turn, one); err != nil {
			t.Fatal(err)
		}
		if follows(log, one, time.Minute) {
			t.Error("Leave by a non-holder released the lease")
		}
		if err := log.Leave(ctx, turn, other); err != nil {
			t.Fatal(err)
		}
		renew(other, time.Minute, false)
		if !follows(open(t), one, time.Minute) {
			t.Error("lease was not granted after the holder left")
		}
	})

	t.Run("concurrent follow grants the lease once", func(t *testing.T) {
		t.Parallel()
		turn := uuid.New()
		var given atomic.Int32
		var asked sync.WaitGroup
		for range 8 {
			log := open(t)
			asked.Go(func() {
				mine, err := log.Follow(ctx, turn, uuid.New(), time.Minute)
				if err != nil {
					t.Error(err)
				}
				if mine {
					given.Add(1)
				}
			})
		}
		asked.Wait()
		if given.Load() != 1 {
			t.Errorf("%d of 8 concurrent followers got the lease, want 1", given.Load())
		}
	})

	t.Run("announce reaches the watchers of the channel", func(t *testing.T) {
		t.Parallel()
		asked, connected := open(t), open(t)
		channel, other := "tests:"+uuid.NewString(), "tests:"+uuid.NewString()
		watching, stop := context.WithCancel(ctx)
		told := make(chan uuid.UUID, 100)
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			connected.Watch(watching, channel, func(turn uuid.UUID) { told <- turn })
		}()

		// Announcements made before the watcher subscribes are lost, so each
		// turn is announced until it is heard.
		for range 2 {
			turn, heard := uuid.New(), false
			deadline := time.After(10 * time.Second)
			for !heard {
				if err := asked.Announce(ctx, channel, turn); err != nil {
					t.Fatal(err)
				}
				select {
				case got := <-told:
					heard = got == turn
				case <-time.After(20 * time.Millisecond):
				case <-deadline:
					t.Fatal("announcement not received")
				}
			}
		}
		// Announcements on another channel are not delivered.
		stranger := uuid.New()
		if err := asked.Announce(ctx, other, stranger); err != nil {
			t.Fatal(err)
		}
		for moment, passed := time.After(100*time.Millisecond), false; !passed; {
			select {
			case turn := <-told:
				if turn == stranger {
					t.Error("received an announcement from another channel")
				}
			case <-moment:
				passed = true
			}
		}

		stop()
		select {
		case <-stopped:
		case <-time.After(10 * time.Second):
			t.Error("Watch did not return after its context was canceled")
		}
	})
}
