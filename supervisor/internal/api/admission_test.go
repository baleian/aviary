package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/capacity"
	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/metrics"
	"aviary/supervisor/internal/store"
)

func fromPerson(ctx context.Context, person store.Person) context.Context {
	return context.WithValue(ctx, callerKey{}, &caller{person: &auth.Caller{Issuer: person.Issuer, Subject: person.Subject}})
}

func admissionAPI(size int64) *api {
	d := driver.New(driver.Config{MaxMessageBytes: size}, nil, nil, nil, nil)
	return &api{admission: newAdmission(size, metrics.New(nil)), driver: d}
}

var (
	alice = store.Person{Issuer: "test", Subject: "alice"}
	bob   = store.Person{Issuer: "test", Subject: "bob"}
)

// hold takes so much of the limit for the person.
func hold(t *testing.T, limit *capacity.Limit[store.Person], who store.Person, n int64) func() {
	t.Helper()
	free, err := limit.Acquire(t.Context(), who, n, 0)
	if err != nil {
		t.Fatal(err)
	}
	return free
}

func full(t *testing.T, limit *capacity.Limit[store.Person], who store.Person, n int64) bool {
	t.Helper()
	free, err := limit.Acquire(t.Context(), who, n, 0)
	if err == nil {
		free()
	}
	return errors.Is(err, capacity.ErrBusy)
}

// sending passes a request to an agent, with a body of the size, through the
// admission, and returns what refused it, if it did not get to do.
func sending(t *testing.T, a *api, who store.Person, method string, size int64, do func(ctx context.Context)) (code string) {
	t.Helper()
	r := httptest.NewRequestWithContext(fromPerson(t.Context(), who), method, "/a2a/agents/test", nil)
	r.ContentLength = size
	w := httptest.NewRecorder()
	a.admit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { do(r.Context()) })).ServeHTTP(w, r)
	var refused v1.Error
	_ = json.Unmarshal(w.Body.Bytes(), &refused)
	return refused.Code
}

// A cancellation or an answer takes effect with every place at work taken. Its
// answer then leaves the reserve, however long it takes, and once the request
// is over nothing can take a place for it.
func TestControlReplyAdmission(t *testing.T) {
	for _, waits := range []bool{true, false} {
		h := a2aHandler{admissionAPI(1 << 20)}
		working := hold(t, h.calls, alice, 32)
		var reply context.Context
		code := sending(t, h.api, alice, "POST", 200, func(ctx context.Context) {
			reply = ctx
			if !full(t, h.controls, alice, 2) {
				t.Error("the request is not in the reserve")
			}
			if err := h.connectFor(ctx, uuid.New(), waits); err != nil {
				t.Fatal(err)
			}
			if full(t, h.controls, alice, 2) || !full(t, h.connections, alice, 512) {
				t.Error("the answer has no connection")
			}
		})
		if code != "" || !errors.Is(h.connectFor(reply, uuid.New(), true), context.Canceled) {
			t.Fatal("a late stream could still take a place", code)
		}
		if full(t, h.controls, alice, 2) || full(t, h.connections, alice, 512) {
			t.Fatal("a place was not given back")
		}
		working()

		// At work, only one that waits needs a connection. It stays at work
		// until it has nothing left to do.
		sending(t, h.api, alice, "POST", 200, func(ctx context.Context) {
			if err := h.connectFor(ctx, uuid.New(), waits); err != nil {
				t.Fatal(err)
			}
			if !full(t, h.calls, alice, 32) || full(t, h.connections, alice, 512) != waits {
				t.Errorf("waits %v: in the wrong place", waits)
			}
			finishWork(ctx)
			if full(t, h.calls, alice, 32) || full(t, h.connections, alice, 512) != waits {
				t.Errorf("waits %v: is still at work", waits)
			}
		})
		if full(t, h.calls, alice, 32) {
			t.Fatal("the place at work was not given back")
		}

		// It has taken effect, so without room the error names the task.
		opened := hold(t, h.connections, alice, 512)
		id := uuid.New()
		sending(t, h.api, alice, "POST", 200, func(ctx context.Context) {
			var refusal *a2a.Error
			if err := h.connectFor(ctx, id, true); !errors.As(err, &refusal) || !strings.Contains(refusal.Error(), id.String()) {
				t.Errorf("without room: %v", err)
			}
			if !full(t, h.calls, alice, 32) {
				t.Error("the request lost its place")
			}
		})
		opened()
	}
}

// Whoever finds no place waits in line for a while. A message to an agent is
// read in the reserve meanwhile, and gives that back once it turns out to be
// no cancellation or answer.
func TestWaitingInLine(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := admissionAPI(8 << 20)
		for _, test := range []struct {
			name, method string
			size         int64
			// after is when a place becomes free, and took how long it takes.
			after, took   time.Duration
			early, refuse bool
		}{
			{"a place in time", "GET", 0, time.Second, time.Second, false, false},
			{"no place", "GET", 0, time.Hour, turnWait, false, true},
			{"a message", "POST", 200, time.Second, time.Second, true, false},
			{"a message without a place", "POST", readFirst, time.Hour, turnWait, true, true},
			{"a message of an unknown size", "POST", -1, time.Second, 0, true, true},
			{"a long message", "POST", readFirst + 1, time.Second, time.Second, false, false},
			{"a long message without a place", "POST", readFirst + 1, time.Hour, turnWait, false, true},
		} {
			free := sync.OnceFunc(hold(t, a.calls, alice, 32))
			time.AfterFunc(test.after, free)
			start, early, refused := time.Now(), false, false
			code := sending(t, a, alice, test.method, test.size, func(ctx context.Context) {
				early = full(t, a.controls, alice, 2)
				err := a.takeTurn(ctx)
				refused = errors.Is(err, errA2ABusy)
				if !refused && (full(t, a.controls, alice, 2) || !full(t, a.calls, alice, 32)) {
					t.Errorf("%s: in the wrong place, %v", test.name, err)
				}
			})
			if early != test.early || refused != (test.early && test.refuse) || code == "request_busy" != (!test.early && test.refuse) || time.Since(start) != test.took {
				t.Errorf("%s: early %v, refused %v or with %q after %v", test.name, early, refused, code, time.Since(start))
			}
			free()
			if full(t, a.calls, alice, 32) || full(t, a.controls, alice, 2) || full(t, a.bodies, alice, 8<<20) {
				t.Fatalf("%s: a place was not given back", test.name)
			}
		}
	})
}

// Whoever waits for a sandbox takes no place at work, and goes back to work in
// its turn once it has it. One that had nothing left to do there stays away.
func TestWaitingAside(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := admissionAPI(1 << 20)
		waiting := func() {
			t.Helper()
			if full(t, a.calls, alice, 32) || !full(t, a.connections, alice, 512) {
				t.Error("the request waits in the wrong place")
			}
		}
		for _, busy := range []bool{false, true} {
			sending(t, a, alice, "GET", 0, func(ctx context.Context) {
				start := time.Now()
				err := a.aside(ctx, func() error {
					waiting()
					time.Sleep(turnWait)
					if busy {
						time.AfterFunc(time.Hour, hold(t, a.calls, alice, 32))
					}
					return nil
				})
				want := turnWait
				if busy {
					want += time.Hour
				}
				if err != nil || !full(t, a.calls, alice, 32) || time.Since(start) != want {
					t.Errorf("back at work after %v: %v", time.Since(start), err)
				}
			})
			if full(t, a.calls, alice, 32) || full(t, a.connections, alice, 512) {
				t.Fatal("a place was not given back")
			}
		}
		sending(t, a, alice, "GET", 0, func(ctx context.Context) {
			failed := errors.New("no worker")
			if err := a.aside(ctx, func() error { return failed }); err != failed || full(t, a.calls, alice, 32) {
				t.Error("after it waited for nothing:", err)
			}
		})
		sending(t, a, alice, "GET", 0, func(ctx context.Context) {
			if err := a.stayOpen(ctx); err != nil {
				t.Fatal(err)
			}
			defer hold(t, a.calls, alice, 32)()
			if err := a.aside(ctx, func() error { return nil }); err != nil {
				t.Error("went back to work:", err)
			}
		})
		defer hold(t, a.connections, alice, 512)()
		sending(t, a, alice, "GET", 0, func(ctx context.Context) {
			err := a.aside(ctx, func() error { t.Error("waits without a connection"); return nil })
			if !errors.Is(err, capacity.ErrBusy) {
				t.Error("without room:", err)
			}
		})
	})
}

// A request is in line for the database since it began to work, or to be read
// in the reserve. One that only waits is in line anew each time that it looks.
func TestTurnForTheDatabase(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := admissionAPI(1 << 20)
		since := func(ctx context.Context, want time.Time) {
			t.Helper()
			for range 2 {
				if got := placeOf(ctx).since(); !got.Equal(want) {
					t.Errorf("in line since %v, want %v", got, want)
				}
				time.Sleep(time.Second)
			}
		}
		anew := func(ctx context.Context) {
			t.Helper()
			if got := placeOf(ctx).since(); !got.Equal(time.Now()) {
				t.Errorf("in line since %v", got)
			}
		}
		sending(t, a, alice, "GET", 0, func(ctx context.Context) {
			began := time.Now()
			since(ctx, began)
			if err := a.aside(ctx, func() error { time.Sleep(time.Second); anew(ctx); return nil }); err != nil {
				t.Fatal(err)
			}
			since(ctx, began)
			if err := a.stayOpen(ctx); err != nil {
				t.Fatal(err)
			}
			time.Sleep(time.Second)
			anew(ctx)
		})
		working := hold(t, a.calls, alice, 32)
		time.AfterFunc(turnWait/2, working)
		sending(t, a, alice, "POST", 200, func(ctx context.Context) {
			began := time.Now()
			if got := placeOf(ctx).since(); !got.Equal(began) {
				t.Errorf("in the reserve, in line since %v, want %v", got, began)
			}
			if err := a.takeTurn(ctx); err != nil {
				t.Fatal(err)
			}
			since(ctx, began.Add(turnWait/2))
		})
	})
}

// One caller's long bodies wait for each other unread. They take no place
// meanwhile, and leave room for someone else and for short messages.
func TestBodyAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const size = 8 << 20
		a := admissionAPI(size)
		read := hold(t, a.bodies, alice, size-1)
		start := time.Now()
		if code := sending(t, a, alice, "POST", size, func(context.Context) { t.Error("read too much") }); code != "request_busy" || time.Since(start) != turnWait {
			t.Fatalf("a second long body: %q after %v", code, time.Since(start))
		}
		waiting := make(chan string)
		go func() { waiting <- sending(t, a, alice, "POST", size, func(context.Context) {}) }()
		synctest.Wait()
		if full(t, a.calls, alice, 32) {
			t.Error("a body that waits has a place at work")
		}
		for _, other := range []struct {
			who  store.Person
			size int64
		}{{bob, -1}, {bob, size}, {alice, 1}} {
			code := sending(t, a, other.who, "POST", other.size, func(ctx context.Context) {
				if other.who == bob && !full(t, a.bodies, bob, size) {
					t.Errorf("%+v: the body does not count", other)
				}
				// A request that only waits has no use for its body any more.
				if err := a.stayOpen(ctx); err != nil || full(t, a.bodies, bob, size) {
					t.Errorf("%+v: the body still counts, %v", other, err)
				}
			})
			if code != "" {
				t.Errorf("%+v: %s", other, code)
			}
		}
		read()
		if code := <-waiting; code != "" {
			t.Fatal("the body that waited:", code)
		}
	})
}

func TestDownloadAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := admissionAPI(1 << 20)
		// However slowly a file is read, it takes no place at work.
		sending(t, a, alice, "GET", 0, func(ctx context.Context) {
			free, err := a.download(ctx, 1)
			if err != nil {
				t.Fatal(err)
			}
			defer free()
			if full(t, a.calls, alice, 32) || !full(t, a.connections, alice, 512) {
				t.Error("the file is in the wrong place")
			}
		})
		alice, bob := fromPerson(t.Context(), alice), fromPerson(t.Context(), bob)
		for _, size := range []int64{8 << 20, -1} {
			free, err := a.download(alice, size)
			if err != nil {
				t.Fatal(err)
			}
			defer free()
		}
		now := time.Now()
		if _, err := a.download(alice, 1); !errors.Is(err, capacity.ErrBusy) || time.Since(now) == 0 {
			t.Fatal("extra reader", err)
		}
		free, err := a.download(bob, -1)
		if err != nil {
			t.Fatal(err)
		}
		free()
	})
}
