package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/capacity"
)

func TestRequestCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		s := &Store{access: newAccess(4)}
		a := Person{"one", "guest"}
		b := Person{"two", "guest"}
		request := func(who Person, control bool) func() {
			t.Helper()
			free, err := s.Request(ctx, who, control)
			if err != nil {
				t.Fatal(err)
			}
			return free
		}
		refused := func(who Person, control bool) {
			t.Helper()
			if _, err := s.Request(ctx, who, control); !errors.Is(err, capacity.ErrBusy) {
				t.Fatal("unexpected admission", err)
			}
		}
		free := request(a, false)
		refused(a, false)
		other := request(b, false)
		other()
		gateway, err := s.SandboxRequest(ctx, uuid.New())
		if err != nil {
			t.Fatal(err)
		}
		refused(b, false)
		release := request(b, true)
		refused(a, true)
		release()
		gateway()
		free()
		// No caller can take the whole control budget.
		defer request(a, true)()
		defer request(a, true)()
		refused(a, true)
		defer request(b, true)()
	})
}

// Every window reads its lists at the same time, and every stream its turn.
func TestRequestBurst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Store{access: newAccess(4)}
		var reads sync.WaitGroup
		for n := range 400 {
			reads.Go(func() {
				done, err := s.Request(t.Context(), Person{"one", fmt.Sprint(n % 4)}, false)
				if err != nil {
					t.Error(err)
					return
				}
				time.Sleep(8 * time.Millisecond)
				done()
			})
		}
		reads.Wait()
	})
}

func TestSmallPool(t *testing.T) {
	for n := int64(1); n <= 3; n++ {
		s := &Store{access: newAccess(n)}
		for _, control := range []bool{false, true} {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			done, err := s.Request(ctx, Person{}, control)
			cancel()
			if err != nil {
				t.Fatalf("pool of %d: %v", n, err)
			}
			done()
		}
	}
}
