package driver

import (
	"context"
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
	"aviary/supervisor/internal/sandbox/sandboxtest"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

type unavailableTags struct {
	*sandboxtest.Service
}

func (s unavailableTags) DeleteTag(context.Context, string) error {
	return context.DeadlineExceeded
}

func TestForkRetriesOnlyTemporaryTagAfterCommit(t *testing.T) {
	t.Parallel()
	i, next, source := forkOfOldSession(t)
	d := New(i.config, unavailableTags{i.service}, i.store, i.events, metrics.New(nil))
	fork, err := d.Fork(ctx, source.ID, store.Person{}, nil)
	if err != nil || len(i.service.Tags()) != 1 {
		t.Fatalf("fork: %v, tags = %v", err, i.service.Tags())
	}
	storetest.Exec(t, i.database, "update session_cleanup set retry_at = now()")
	next.retrySessionCleanup(ctx)
	if len(i.service.Tags()) != 0 || i.service.UID(fork.Sandbox) != fork.SandboxUID || i.service.UID(source.Sandbox) != source.SandboxUID {
		t.Fatalf("retry affected a live sandbox or left a tag: %v, %v", i.service.Made(), i.service.Tags())
	}
}

func (i *installation) sessionWithFiles(d *Driver) (store.Session, []uuid.UUID) {
	i.t.Helper()
	agent, err := i.store.Agent(ctx, i.session(store.Agent{}).AgentID)
	if err != nil {
		i.t.Fatal(err)
	}
	var files []uuid.UUID
	for _, name := range []string{"a.txt", "b.txt"} {
		file, err := d.CreateFile(ctx, agent, name, "text/plain", 5, store.Person{})
		if err != nil {
			i.t.Fatal(err)
		}
		if err := d.WriteFile(ctx, file, strings.NewReader("notes")); err != nil {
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
	if _, err := i.service.Create(ctx, sandbox.Request{Session: session.ID}); err != nil {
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
	if _, err := i.service.Create(ctx, sandbox.Request{Session: session.ID}); err != nil {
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
	i.service.Operate(name, 1)
	d := i.driverWithLog(i.log)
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

func TestDeleteAgentWaitsForBusySandbox(t *testing.T) {
	t.Parallel()
	i, d, session := runningSandbox(t)
	i.service.Operate(session.Sandbox, 1)
	if _, err := d.DeleteAgent(ctx, session.AgentID); err != nil {
		t.Fatal(err)
	}
	if ended := i.sessionOf(session.ID); ended.Sandbox != "" || i.service.UID(session.Sandbox) != "" {
		t.Fatal("agent deletion left the sandbox for a later sweep")
	}
}

type busyFork struct {
	*sandboxtest.Service
	child string
}

func (s *busyFork) CreateFrom(ctx context.Context, request sandbox.Request, tag string) (string, error) {
	uid, err := s.Service.CreateFrom(ctx, request, tag)
	if err != nil {
		return "", err
	}
	s.child = sandbox.ID(request.Atespace, request.Session)
	s.Operate(s.child, 1)
	return uid, context.DeadlineExceeded
}

func TestForkRetriesBusySandbox(t *testing.T) {
	t.Parallel()
	i, next, source := forkOfOldSession(t)
	service := &busyFork{Service: i.service}
	d := New(i.config, service, i.store, i.events, metrics.New(nil))
	if _, err := d.Fork(ctx, source.ID, store.Person{}, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("fork: %v", err)
	}
	if service.UID(service.child) == "" || len(service.Tags()) != 1 {
		t.Fatal("expected both the busy child and its temporary tag to remain")
	}
	storetest.Exec(t, i.database, "update session_cleanup set retry_at = now()")
	next.retrySessionCleanup(ctx)
	if service.UID(service.child) != "" || len(service.Tags()) != 0 || service.UID(source.Sandbox) != source.SandboxUID {
		t.Fatalf("after retry: sandboxes = %v, tags = %v", service.Made(), service.Tags())
	}
}

func TestSessionDeletionLeavesAReplacementAlone(t *testing.T) {
	i := install(t)
	session := i.idle()
	req := sandbox.Request{Session: session.ID}
	name := sandbox.Name(session.ID)
	if _, err := i.service.Create(ctx, req); err != nil {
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
	if _, err := i.service.Create(ctx, req); err != nil {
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

// The object server accepts DELETE but never replies. A failed fork must
// leave a retry for its copies without deleting the source or waiting for
// a separate timeout per file.
func TestForkCleanupTimeout(t *testing.T) {
	t.Parallel()
	i := install(t)
	backend := objectstest.New(t)
	i.config.MaxFileBytes, i.config.SnapshotRetention = 1024, time.Hour
	i.config.Objects = backend.Store(t, "s3://files/")
	source, _ := i.sessionWithFiles(i.driverWithLog(i.log))
	storetest.Exec(t, i.database, `create function reject_fork() returns trigger language plpgsql as $$
		begin raise exception 'reject fork'; end $$;
		create constraint trigger reject_fork after insert on sessions
		deferrable initially deferred for each row execute function reject_fork()`)

	var deletes atomic.Int32
	release := make(chan struct{})
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deletes.Add(1)
			select {
			case <-r.Context().Done():
			case <-release:
			}
			return
		}
		backend.ServeHTTP(w, r)
	}))
	defer proxy.Close()
	defer close(release)
	i.config.Objects = (&objectstest.Server{Server: proxy}).Store(t, "s3://files/")
	driver := i.driverWithLog(i.log)
	result := make(chan error, 1)
	go func() {
		_, err := driver.Fork(t.Context(), source.ID, store.Person{}, nil)
		result <- err
	}()
	select {
	case err := <-result:
		if err == nil || !strings.Contains(err.Error(), "reject fork") {
			t.Fatalf("fork error: %v", err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("fork blocked on object deletion")
	}
	if deletes.Load() != 1 || len(backend.Keys("files", "")) != 4 {
		t.Fatalf("deletes = %d, keys = %v", deletes.Load(), backend.Keys("files", ""))
	}

	storetest.Exec(t, i.database, "update session_cleanup set retry_at = now()")
	i.config.Objects = backend.Store(t, "s3://files/")
	i.driverWithLog(i.log).retrySessionCleanup(ctx)
	if len(backend.Keys("files", "")) != 2 || i.service.Tags()[source.Snapshot] == "" {
		t.Fatalf("after retry: keys = %v, tags = %v", backend.Keys("files", ""), i.service.Tags())
	}
}

func TestSandboxCreatedAfterSessionDeletion(t *testing.T) {
	t.Parallel()
	i := install(t)
	d := i.driverWithLog(i.log)
	block := blockedCreation{i.service, make(chan uuid.UUID, 1), make(chan struct{})}
	d.sandboxes = block
	turn := i.send(d, i.session(store.Agent{}), "first")
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.dispatch(t.Context())
	}()
	select {
	case <-block.called:
	case <-time.After(3 * time.Second):
		t.Fatal("placement never reached Create")
	}

	next := New(i.config, i.service, storetest.Open(t, i.database), i.events, metrics.New(nil))
	if _, err := next.Cancel(ctx, turn.ID, store.Person{}, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := next.EndSession(ctx, turn.SessionID); err != nil {
		t.Fatal(err)
	}
	if err := next.DeleteSession(ctx, turn.SessionID); err != nil {
		t.Fatal(err)
	}
	close(block.resume)
	<-done
	name := sandbox.Name(turn.SessionID)
	if i.service.UID(name) == "" {
		t.Fatal("expected a late creation")
	}
	i.service.Operate(name, 1)
	next.retrySessionCleanup(ctx)
	if i.service.UID(name) == "" {
		t.Fatal("expected a busy sandbox")
	}
	storetest.Exec(t, i.database, "update session_cleanup set retry_at = now()")
	next.retrySessionCleanup(ctx)
	if i.service.UID(name) != "" {
		t.Fatal("late sandbox survived cleanup")
	}
}

func TestLateCreationKeepsSnapshot(t *testing.T) {
	t.Parallel()
	i, d, source := forkOfOldSession(t)
	ended, err := d.EndSession(ctx, source.ID)
	if err != nil || ended.Snapshot == "" {
		t.Fatal(ended, err)
	}
	// Placement held the old queue entry until after retention tagged
	// the previous actor and removed it.
	if _, _, err := d.create(ctx, source.ID, "", "opencode", sandbox.Egress{}); !errors.Is(err, store.ErrChanged) {
		t.Fatal(err)
	}
	d.retrySessionCleanup(ctx)
	if i.service.UID(source.Sandbox) != "" || i.service.Tags()[ended.Snapshot] == "" {
		t.Fatal("late actor survived or the retained snapshot was lost")
	}

	// A retry which finds someone else's actor must not queue it.
	replacement, err := i.service.Create(ctx, sandbox.Request{Session: source.ID})
	if err != nil || replacement == "" {
		t.Fatal(err)
	}
	if _, _, err := d.create(ctx, source.ID, "", "opencode", sandbox.Egress{}); !errors.Is(err, store.ErrChanged) {
		t.Fatal(err)
	}
	d.retrySessionCleanup(ctx)
	if i.service.UID(source.Sandbox) != replacement {
		t.Fatal("deleted an actor found by name")
	}
}

type lostForkReply struct {
	*sandboxtest.Service
	child sandbox.Request
	tag   string
}

func (s *lostForkReply) CreateFrom(ctx context.Context, request sandbox.Request, tag string) (string, error) {
	if _, err := s.Service.CreateFrom(ctx, request, tag); err != nil {
		return "", err
	}
	s.child, s.tag = request, tag
	return "", context.DeadlineExceeded
}

type unavailableForkLookup struct{ Sandboxes }

func (unavailableForkLookup) Sandbox(context.Context, string) (sandbox.Sandbox, error) {
	return sandbox.Sandbox{}, context.DeadlineExceeded
}

func TestForkLostCreationReply(t *testing.T) {
	for _, scenario := range []string{"temporary tag", "parent snapshot", "lookup failure", "different origin", "replacement after conflict"} {
		t.Run(scenario, func(t *testing.T) {
			t.Parallel()
			i, d, source := forkOfOldSession(t)
			ended := scenario == "parent snapshot"
			if ended {
				if _, err := d.EndSession(ctx, source.ID); err != nil {
					t.Fatal(err)
				}
			}
			lost := &lostForkReply{Service: i.service}
			d.sandboxes = lost
			if _, err := d.Fork(ctx, source.ID, store.Person{}, nil); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatal(err)
			}
			name := sandbox.ID(lost.child.Atespace, lost.child.Session)
			if i.service.UID(name) == "" || i.service.Tags()[lost.tag] == "" {
				t.Fatal("expected a child and its source")
			}

			next := New(i.config, i.service, storetest.Open(t, i.database), i.events, metrics.New(nil))
			retry := func() {
				storetest.Exec(t, i.database, "update session_cleanup set retry_at = now()")
				next.retrySessionCleanup(ctx)
			}
			var want string
			switch scenario {
			case "lookup failure":
				next.sandboxes = unavailableForkLookup{i.service}
				retry()
				if i.service.UID(name) == "" || i.service.Tags()[lost.tag] == "" {
					t.Fatal("lost the child or its tag during an inconclusive lookup")
				}
				next.sandboxes = i.service
			case "different origin":
				i.service.Lose(name)
				uid, err := i.service.Create(ctx, lost.child)
				if err != nil || uid == "" {
					t.Fatal(err)
				}
				want = uid
			case "replacement after conflict":
				i.service.Operate(name, 1)
				retry()
				if i.service.UID(name) == "" || i.service.Tags()[lost.tag] == "" {
					t.Fatal("dropped the busy child or its tag")
				}
				// Even the same source tag cannot replace the first observed UID.
				i.service.Lose(name)
				uid, err := i.service.CreateFrom(ctx, lost.child, lost.tag)
				if err != nil || uid == "" {
					t.Fatal(err)
				}
				want = uid
			}
			retry()
			if i.service.UID(name) != want || (i.service.Tags()[lost.tag] != "") != ended {
				t.Fatalf("child = %q, want %q, tags = %v", i.service.UID(name), want, i.service.Tags())
			}
			if !ended && i.service.UID(source.Sandbox) != source.SandboxUID {
				t.Fatal("disturbed the parent")
			}
		})
	}
}
