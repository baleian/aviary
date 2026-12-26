package app

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"

	"aviary/supervisor/internal/api"
	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/metrics"
	"aviary/supervisor/internal/spaces"
)

func TestOpenAtStartup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		unreachable := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
		attempts := 0
		client, err := openAtStartup(t.Context(), "test", func() (string, error) {
			attempts++
			if attempts == 1 {
				return "", unreachable
			}
			return "connected", nil
		})
		if err != nil || client != "connected" || attempts != 2 {
			t.Fatalf("connection after %d attempts = %q, %v", attempts, client, err)
		}

		denied := errors.New("access denied")
		start := time.Now()
		_, err = openAtStartup(t.Context(), "test", func() (string, error) { return "", denied })
		if !errors.Is(err, denied) || time.Since(start) != 0 {
			t.Fatal("retried a permanent failure")
		}
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		_, err = openAtStartup(ctx, "test", func() (string, error) {
			stop()
			return "", unreachable
		})
		if !errors.Is(err, context.Canceled) || time.Since(start) != 0 {
			t.Fatal("did not stop waiting at shutdown")
		}
	})
}

// A stopped Supervisor still serves HTTP during handover.
func TestSupervisorReadinessDuringHandover(t *testing.T) {
	t.Parallel()
	i, client := declaring(t)
	ctx, stop := context.WithCancel(t.Context())
	ev := events.New(i.log, i.retention)
	d := driver.New(i.config, i.service, i.store, ev, metrics.New(nil))
	r := spaces.New(i.store, i.service, d, client, i.declared.namespace, "test", spacesEvery, nil)
	h, wait := api.New(ctx, ctx, i.store, ev, d, "", api.Callers{Spaces: r}, api.Secrets{}, nil, metrics.New(nil))
	var running sync.WaitGroup
	defer running.Wait()
	defer wait()
	defer stop()
	status := func(path string) int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w.Code
	}
	unready := func() {
		t.Helper()
		if got := status("/readyz"); got != http.StatusServiceUnavailable {
			t.Fatalf("readiness = %d, want 503", got)
		}
		if got := status("/healthz"); got != http.StatusNoContent {
			t.Fatalf("liveness = %d, want 204", got)
		}
	}
	unready()
	running.Go(func() { d.Run(ctx) })
	eventually(t, "the Driver is ready", d.Ready)
	unready()
	running.Go(func() { r.Run(ctx) })
	eventually(t, "the Supervisor is ready", func() bool { return status("/readyz") == http.StatusNoContent })
	stop()
	unready()
}

type unavailableLog struct {
	events.Log
	down atomic.Bool
}

func (l *unavailableLog) CheckWrites(ctx context.Context) error {
	if l.down.Load() {
		return errors.New("event log unreachable")
	}
	return l.Log.CheckWrites(ctx)
}

func TestSupervisorReadinessRecovers(t *testing.T) {
	t.Parallel()
	i := install(t, func(c *driver.Config) { c.Sweep = 100 * time.Millisecond })
	log := &unavailableLog{Log: i.log}
	i.log = log
	s := i.supervisor()
	want := func(status int) {
		t.Helper()
		eventually(t, http.StatusText(status), func() bool {
			return s.request("GET", "/readyz", "", nil) == status
		})
		if got := s.request("GET", "/healthz", "", nil); got != http.StatusNoContent {
			t.Fatalf("liveness = %d, want 204", got)
		}
	}
	want(http.StatusNoContent)
	log.down.Store(true)
	want(http.StatusServiceUnavailable)
	log.down.Store(false)
	want(http.StatusNoContent)

	// Stall the queue and recovery scans while the HTTP listener and
	// the event log are both healthy.
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, i.database)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, "begin; lock table turns in access exclusive mode"); err != nil {
		t.Fatal(err)
	}
	want(http.StatusServiceUnavailable)
	if _, err := conn.Exec(ctx, "rollback"); err != nil {
		t.Fatal(err)
	}
	want(http.StatusNoContent)
}
