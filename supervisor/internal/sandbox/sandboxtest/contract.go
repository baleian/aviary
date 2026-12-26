package sandboxtest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/sandbox"
)

// Sandboxes are the calls that Contract is about.
type Sandboxes interface {
	Create(ctx context.Context, request sandbox.Request) (string, error)
	Sandbox(ctx context.Context, name string) (sandbox.Sandbox, error)
	Resume(ctx context.Context, name string) (sandbox.Sandbox, error)
	Suspend(ctx context.Context, name string, durable bool) (sandbox.Sandbox, error)
}

// Contract checks what becomes of a sandbox when a call to wake it up or to
// put it to sleep is cut short: nothing goes on until such a call is made
// again. The driver's tests rely on Service for this and those of
// sandbox.Client on a stand-in for Substrate, which must not drift apart. slow
// keeps such calls from getting to their end.
func Contract(t *testing.T, sandboxes Sandboxes, slow func(bool)) {
	ctx := context.Background()
	wake := sandboxes.Resume
	sleep := func(ctx context.Context, name string) (sandbox.Sandbox, error) {
		return sandboxes.Suspend(ctx, name, false)
	}
	for _, test := range []struct {
		name      string
		awake     bool
		cut, next func(context.Context, string) (sandbox.Sandbox, error)
		// during is the state after the call that is cut short, and after the
		// state after the next one.
		during, after sandbox.State
	}{
		{"woken up again", false, wake, wake, sandbox.Waking, sandbox.Running},
		{"put to sleep before it is awake", false, wake, sleep, sandbox.Waking, sandbox.Waking},
		{"put to sleep again", true, sleep, sleep, sandbox.FallingAsleep, sandbox.Asleep},
		{"woken up before it sleeps", true, sleep, wake, sandbox.FallingAsleep, sandbox.Running},
	} {
		t.Run(test.name, func(t *testing.T) {
			session := uuid.New()
			name := sandbox.Name(session)
			if _, err := sandboxes.Create(ctx, sandbox.Request{Session: session, Harness: "opencode"}); err != nil {
				t.Fatal(err)
			}
			if test.awake {
				if _, err := wake(ctx, name); err != nil {
					t.Fatal(err)
				}
			}
			becomes := func(want sandbox.State) {
				t.Helper()
				var seen sandbox.Sandbox
				var err error
				for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
					if seen, err = sandboxes.Sandbox(ctx, name); err == nil && seen.State == want {
						return
					}
				}
				t.Fatalf("the sandbox is %q, %v, want %q", seen.State, err, want)
			}
			slow(true)
			call, leave := context.WithCancel(ctx)
			left := make(chan error, 1)
			go func() {
				_, err := test.cut(call, name)
				left <- err
			}()
			becomes(test.during)
			if _, err := test.next(ctx, name); !errors.Is(err, sandbox.ErrOperating) {
				t.Fatal("another call beside the first:", err)
			}
			leave()
			if err := <-left; err == nil {
				t.Fatal("the call was not cut short")
			}
			slow(false)
			becomes(test.during)
			_, err := test.next(ctx, name)
			if refused := errors.Is(err, sandbox.ErrOperating); refused != (test.during == test.after) || err != nil && !refused {
				t.Fatal("the next call:", err)
			}
			becomes(test.after)
		})
	}
}
