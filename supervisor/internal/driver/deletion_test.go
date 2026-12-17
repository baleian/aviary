package driver

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/metrics"
	"aviary/supervisor/internal/objects/objectstest"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

func (i *installation) sessionWithFiles(d *Driver) (store.Session, []uuid.UUID) {
	i.t.Helper()
	agent, err := i.store.Agent(ctx, i.session(store.Agent{}).AgentID)
	if err != nil {
		i.t.Fatal(err)
	}
	var files []uuid.UUID
	for _, name := range []string{"a.txt", "b.txt"} {
		file, err := d.Upload(ctx, agent, name, "text/plain", 5, strings.NewReader("notes"), store.Person{})
		if err != nil {
			i.t.Fatal(err)
		}
		files = append(files, file.ID)
	}
	session, turn, _, err := i.store.CreateSession(ctx, agent.ID, uuid.New(), sent("hello"), 0, nil, store.Person{}, "", files...)
	if err != nil {
		i.t.Fatal(err)
	}
	if _, err := d.Cancel(ctx, turn.ID, store.Person{}, ""); err != nil {
		i.t.Fatal(err)
	}
	if err := i.service.Create(ctx, sandbox.Request{Session: session.ID}); err != nil {
		i.t.Fatal(err)
	}
	if ok, err := i.store.SetSandbox(ctx, session.ID, sandbox.Name(session.ID), i.service.UID(sandbox.Name(session.ID))); err != nil || !ok {
		i.t.Fatalf("set sandbox = %t, %v", ok, err)
	}
	ended, err := d.EndSession(ctx, session.ID)
	if err != nil || ended.Snapshot == "" {
		i.t.Fatalf("ended session = %+v, %v", ended, err)
	}
	return ended, files
}

func TestSessionDeletionCommitFailure(t *testing.T) {
	t.Parallel()
	i := install(t)
	backend := objectstest.New(t)
	i.config.Objects = backend.Store(t, "s3://files/")
	i.config.MaxFileBytes, i.config.SnapshotRetention = 1024, time.Hour
	d := New(i.config, i.service, i.store, i.events, metrics.New(nil))
	session, ids := i.sessionWithFiles(d)

	// Fail at COMMIT, after every DELETE statement succeeded.
	storetest.Exec(t, i.database, `create function reject_delete() returns trigger language plpgsql as $$
		begin raise exception 'reject deletion'; end $$;
		create constraint trigger reject_delete after delete on sessions
		deferrable initially deferred for each row execute function reject_delete()`)
	if err := d.DeleteSession(ctx, session.ID); err == nil || !strings.Contains(err.Error(), "reject deletion") {
		t.Fatalf("delete = %v, want the failed commit", err)
	}
	d.retrySessionCleanup(ctx)
	if got := i.sessionOf(session.ID); got.Snapshot != session.Snapshot || i.service.Tags()[got.Snapshot] == "" {
		t.Errorf("snapshot after rollback = %q, tags = %v", got.Snapshot, i.service.Tags())
	}
	files, err := i.store.Files(ctx, ids)
	if err != nil || len(files) != 2 {
		t.Fatalf("files after rollback = %v, %v", files, err)
	}
	for _, file := range files {
		part, err := d.ReadFile(ctx, file, "")
		if err != nil {
			t.Errorf("read after rollback: %v", err)
			continue
		}
		part.Body.Close()
	}
}

func TestSessionDeletionDuringSnapshotCreation(t *testing.T) {
	t.Parallel()
	i := install(t)
	session := i.idle()
	name := sandbox.Name(session.ID)
	if err := i.service.Create(ctx, sandbox.Request{Session: session.ID}); err != nil {
		t.Fatal(err)
	}
	if ok, err := i.store.SetSandbox(ctx, session.ID, name, i.service.UID(name)); err != nil || !ok {
		t.Fatalf("set sandbox = %t, %v", ok, err)
	}
	if _, err := i.store.EndSession(ctx, session.ID, ""); err != nil {
		t.Fatal(err)
	}
	// Another Supervisor has tagged the sandbox but has yet to record it.
	if _, err := i.service.Tag(ctx, name, name); err != nil {
		t.Fatal(err)
	}
	d := New(i.config, stuck{i.service}, i.store, i.events, metrics.New(nil))
	if err := d.DeleteSession(ctx, session.ID); err != nil {
		t.Fatal(err)
	}
	if i.service.State(name) == "" || i.service.Tags()[name] == "" {
		t.Fatal("expected the sandbox and its unrecorded tag to be pending")
	}
	storetest.Exec(t, i.database, "update session_cleanup set retry_at = now()")
	next := New(i.config, i.service, storetest.Open(t, i.database), i.events, metrics.New(nil))
	next.retrySessionCleanup(ctx)
	if i.service.State(name) != "" || i.service.Tags()[name] != "" {
		t.Error("the sandbox or its tag survived cleanup")
	}
}

func TestSessionDeletionLeavesAReplacementAlone(t *testing.T) {
	i := install(t)
	session := i.idle()
	req := sandbox.Request{Session: session.ID}
	name := sandbox.Name(session.ID)
	if err := i.service.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	if ok, err := i.store.SetSandbox(ctx, session.ID, name, i.service.UID(name)); err != nil || !ok {
		t.Fatalf("set sandbox = %t, %v", ok, err)
	}
	if _, err := i.store.EndSession(ctx, session.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := i.store.DeleteSession(ctx, session.ID); err != nil {
		t.Fatal(err)
	}
	i.service.Lose(name)
	if err := i.service.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	next := i.driverWithLog(i.log)
	next.retrySessionCleanup(ctx)
	if i.service.UID(name) == "" {
		t.Fatal("deleted the replacement")
	}
}

func TestSessionDeletionDuringFork(t *testing.T) {
	t.Parallel()
	i := install(t)
	backend := objectstest.New(t)
	i.config.Objects = backend.Store(t, "s3://files/")
	i.config.MaxFileBytes, i.config.SnapshotRetention = 1024, time.Hour
	d := New(i.config, i.service, i.store, i.events, metrics.New(nil))
	session, _ := i.sessionWithFiles(d)

	// The deleting Supervisor stops just after the commit, while the fork
	// is copying files and has yet to lock the source for its final check.
	var deleted atomic.Bool
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Amz-Copy-Source") != "" && !deleted.Swap(true) {
			if err := i.store.DeleteSession(ctx, session.ID); err != nil {
				t.Error(err)
			}
		}
		backend.ServeHTTP(w, r)
	}))
	t.Cleanup(proxy.Close)
	i.config.Objects = (&objectstest.Server{Server: proxy}).Store(t, "s3://files/")
	next := New(i.config, i.service, storetest.Open(t, i.database), i.events, metrics.New(nil))
	if _, err := next.Fork(ctx, session.ID, store.Person{}, nil); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("fork = %v, want ErrNotFound", err)
	}
	if keys := backend.Keys("files", ""); len(keys) != 2 || len(i.service.Made()) != 0 {
		t.Fatalf("after the failed fork: keys = %v, sandboxes = %v", keys, i.service.Made())
	}
	next.retrySessionCleanup(ctx)
	if keys := backend.Keys("files", ""); len(keys) != 0 || len(i.service.Tags()) != 0 {
		t.Errorf("after cleanup: keys = %v, tags = %v", keys, i.service.Tags())
	}
}

func TestSessionDeletionRetriesOnlyTheRemainingFile(t *testing.T) {
	t.Parallel()
	i := install(t)
	backend := objectstest.New(t)
	var deletes atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete && deletes.Add(1) == 2 {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	t.Cleanup(proxy.Close)
	i.config.Objects = (&objectstest.Server{Server: proxy}).Store(t, "s3://files/")
	i.config.MaxFileBytes, i.config.SnapshotRetention = 1024, time.Hour
	d := New(i.config, i.service, i.store, i.events, metrics.New(nil))
	session, ids := i.sessionWithFiles(d)
	fork, err := d.Fork(ctx, session.ID, store.Person{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.DeleteSession(ctx, session.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := i.store.Session(ctx, session.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("deleted session: %v, want ErrNotFound", err)
	}
	if files, err := i.store.Files(ctx, ids); err != nil || len(files) != 0 {
		t.Errorf("files still visible = %v, %v", files, err)
	}
	if keys := backend.Keys("files", ""); len(keys) != 3 || deletes.Load() != 2 {
		t.Fatalf("keys = %v, want one original and two copies after two attempts", keys)
	}

	next := New(i.config, i.service, storetest.Open(t, i.database), i.events, metrics.New(nil))
	stop := i.start(next)
	i.eventually("the other Supervisor finishes deleting the original files", func() bool {
		return len(backend.Keys("files", "")) == 2
	})
	stop()
	if deletes.Load() != 3 {
		t.Errorf("deletes = %d, want one retry", deletes.Load())
	}
	copies, err := i.store.SessionFiles(ctx, fork.ID)
	if err != nil || len(copies) != 2 {
		t.Fatalf("files of fork = %v, %v", copies, err)
	}
	for _, file := range copies {
		if data, ok := backend.Object("files", fileKey(file.SpaceID, file.ID)); !ok || string(data) != "notes" {
			t.Errorf("copy %s = %q, want notes", file.ID, data)
		}
	}
}
