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
