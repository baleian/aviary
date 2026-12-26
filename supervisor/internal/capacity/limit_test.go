package capacity

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestSharesAndWaiters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		l := New[string](4, 3, 2)
		first, err := l.Acquire(ctx, "a", 3, 0)
		if err != nil {
			t.Fatal(err)
		}
		second, err := l.Acquire(ctx, "b", 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		queue := func(ctx context.Context, key string) <-chan error {
			result := make(chan error, 1)
			go func() {
				done, err := l.Acquire(ctx, key, 1, time.Second)
				if err == nil {
					done()
				}
				result <- err
			}()
			synctest.Wait()
			return result
		}
		waiting, cancel := context.WithCancel(ctx)
		a := queue(waiting, "a")
		now := time.Now()
		if _, err := l.Acquire(ctx, "a", 1, time.Second); !errors.Is(err, ErrBusy) || time.Since(now) != 0 {
			t.Fatal("caller took the last waiting place", err)
		}
		b := queue(ctx, "b")
		second()
		if err := <-b; err != nil {
			t.Fatal(err)
		}
		cancel()
		if err := <-a; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if _, err := l.Acquire(ctx, "a", 1, time.Second); !errors.Is(err, ErrBusy) || time.Since(now) != time.Second {
			t.Fatal("wrong wait", err)
		}
		first()
		// Without identities, only the global limit applies.
		free, err := l.Acquire(ctx, "", 4, 0)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := l.Acquire(ctx, "b", 1, 0); !errors.Is(err, ErrBusy) {
			t.Fatal("exceeded global budget", err)
		}
		free()
		if len(l.by) != 0 || len(l.queue) != 0 || l.used != 0 {
			t.Fatal("leaked capacity")
		}
	})
}

// Whoever has waited longest is next, however late it got in the queue.
func TestOrderOfWaiters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := New[string](1, 1, 0)
		holding, err := l.Acquire(t.Context(), "", 1, 0)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		served := make(chan string, 4)
		for _, w := range []struct {
			who   string
			since int
		}{{"third", 2}, {"first", 1}, {"fourth", 2}, {"second", 1}} {
			go func() {
				done, err := l.AcquireSince(t.Context(), w.who, 1, Forever, start.Add(time.Duration(w.since)))
				if err != nil {
					t.Error(err)
					return
				}
				served <- w.who
				done()
			}()
			synctest.Wait()
		}
		holding()
		for _, want := range []string{"first", "second", "third", "fourth"} {
			if got := <-served; got != want {
				t.Errorf("%s was served as the %s", got, want)
			}
		}
	})
}
