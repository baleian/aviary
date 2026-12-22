package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/capacity"
	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/store"
)

func fromPerson(ctx context.Context, person store.Person) context.Context {
	return context.WithValue(ctx, callerKey{}, &caller{person: &auth.Caller{Issuer: person.Issuer, Subject: person.Subject}})
}

func admissionAPI(size int64) *api {
	d := driver.New(driver.Config{MaxMessageBytes: size}, nil, nil, nil, nil)
	return &api{admission: newAdmission(size), driver: d}
}

// A reply keeps one connection until the handler exits, even when the
// original action only needed the reserve because of its body size.
func TestControlReplyAdmission(t *testing.T) {
	alice := store.Person{Issuer: "test", Subject: "alice"}
	ctx := fromPerson(t.Context(), alice)
	h := a2aHandler{admissionAPI(1 << 20)}
	hold := func(limit *capacity.Limit[store.Person], n int64) func() {
		t.Helper()
		free, err := limit.Acquire(ctx, alice, n, 0)
		if err != nil {
			t.Fatal(err)
		}
		return free
	}
	for _, test := range []struct {
		limit *capacity.Limit[store.Person]
		share int64
	}{
		{h.calls, 32}, {h.replies, 2}, {h.immediate, 1},
	} {
		var release func()
		switch test.limit {
		case h.calls:
			release = hold(h.bodies, 8<<20)
		case h.replies:
			release = hold(h.calls, 32)
		case h.immediate:
			calls, replies := hold(h.calls, 32), hold(h.replies, 2)
			release = func() { calls(); replies() }
		}
		var reply context.Context
		r := httptest.NewRequestWithContext(ctx, "POST", "/a2a/agents/test", nil)
		r.ContentLength = 1
		h.admit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reply = r.Context()
			if err := h.reserveReply(reply, uuid.New(), test.limit != h.immediate); err != nil {
				t.Fatal(err)
			}
			if test.limit == h.immediate {
				hold(h.controls, 1)()
			} else {
				hold(h.controls, 2)()
			}
			if _, err := test.limit.Acquire(ctx, alice, test.share, 0); !errors.Is(err, capacity.ErrBusy) {
				t.Fatal("reply lost its connection", err)
			}
		})).ServeHTTP(httptest.NewRecorder(), r)
		release()
		if reply == nil || !errors.Is(h.reserveReply(reply, uuid.New(), true), context.Canceled) {
			t.Fatal("a late stream could still take a connection")
		}
		hold(h.calls, 32)()
		hold(h.replies, 2)()
		hold(h.immediate, 1)()
		hold(h.controls, 2)()
	}
}

func TestBodyAdmission(t *testing.T) {
	const size = 8 << 20
	a := admissionAPI(size)
	alice := store.Person{Issuer: "test", Subject: "alice"}
	bob := store.Person{Issuer: "test", Subject: "bob"}
	held, err := a.bodies.Acquire(t.Context(), alice, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer held()
	for _, test := range []struct {
		who        store.Person
		size       int64
		restricted bool
	}{{alice, -1, true}, {alice, size, true}, {alice, size - 1, false}, {bob, -1, false}} {
		r := httptest.NewRequestWithContext(fromPerson(t.Context(), test.who), "POST", "/a2a/agents/test", nil)
		r.ContentLength = test.size
		handler := a.admit(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			if got := ctx.Value(workKey{}).(*requestWork).control != nil; got != test.restricted {
				t.Errorf("%v: control only = %v", test, got)
			}
			finishBody(ctx)
			// The connection stays open after the parser's reservation is gone.
			free, err := a.bodies.Acquire(ctx, bob, size, 0)
			if err != nil {
				t.Fatal(err)
			}
			free()
			w.WriteHeader(http.StatusNoContent)
		}))
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusNoContent {
			t.Errorf("%v: %s", test, w.Body.String())
		}
	}
}

func TestDownloadAdmission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := &api{admission: newAdmission(1 << 20)}
		alice := fromPerson(t.Context(), store.Person{Issuer: "test", Subject: "alice"})
		bob := fromPerson(t.Context(), store.Person{Issuer: "test", Subject: "bob"})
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
