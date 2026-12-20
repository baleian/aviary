// Package sandboxtest provides an in-memory fake of the session sandboxes,
// with a fake runner in each.
package sandboxtest

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/sandbox/runnertest"
)

// Service implements driver.Sandboxes in memory. A sandbox is created asleep,
// as Substrate creates an actor. A sandbox that is put to sleep wakes up with
// a runner that has no turn, unless KeepProcesses is called, and one that is
// reverted always does.
type Service struct {
	*runnertest.Runners
	// server serves the runner of each sandbox under /{name}/.
	server *httptest.Server

	mu        sync.Mutex
	sandboxes map[string]*made
	// slow keeps woken sandboxes starting.
	slow bool
	// draining are the sandboxes whose workers go away.
	draining map[string]bool
	// room is how many sandboxes the workers hold at once, or 0 for any
	// number.
	room int
	// keeps makes the snapshots keep the processes.
	keeps bool
	// atespaces are the atespaces of spaces that exist.
	atespaces map[string]bool
	// tags are the IDs of the tags, each with the sandbox that it was taken
	// of.
	tags map[string]string
}

type made struct {
	request    sandbox.Request
	uid        string
	version    int64
	generation int32
	state      sandbox.State
	message    string
	created    time.Time
	// woken counts the resumes, and durable the durable suspensions.
	woken, durable int
	// operating counts operations that will find the sandbox busy.
	operating int
	runner    *runnertest.Runner
	// from is the tag that the sandbox was created from, if any.
	from string
}

// New returns a Service without sandboxes.
func New(t testing.TB) *Service {
	s := &Service{
		Runners: runnertest.New(t), sandboxes: map[string]*made{}, draining: map[string]bool{}, atespaces: map[string]bool{},
		tags: map[string]string{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/{sandbox}/", func(w http.ResponseWriter, r *http.Request) {
		name := r.PathValue("sandbox")
		s.mu.Lock()
		var runner *runnertest.Runner
		if made := s.sandboxes[name]; made != nil && made.state == sandbox.Running {
			runner = made.runner
		}
		s.mu.Unlock()
		if runner == nil {
			http.Error(w, "sandbox is not running", http.StatusServiceUnavailable)
			return
		}
		// The ID of a sandbox in a space's atespace has a slash, which the
		// path carries escaped.
		inner := r.Clone(r.Context())
		inner.URL.Path, inner.URL.RawPath = strings.TrimPrefix(r.URL.Path, "/"+name), ""
		runner.ServeHTTP(w, inner)
	})
	s.server = httptest.NewServer(mux)
	t.Cleanup(s.server.Close)
	return s
}

func (s *Service) Create(_ context.Context, request sandbox.Request) (string, error) {
	return s.create(request, "")
}

func (s *Service) create(request sandbox.Request, tag string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if request.Atespace != "" && !s.atespaces[request.Atespace] {
		return "", fmt.Errorf("create sandbox in atespace %s, which does not exist", request.Atespace)
	}
	if tag != "" && s.tags[tag] == "" {
		return "", fmt.Errorf("tag %s does not exist", tag)
	}
	name := sandbox.ID(request.Atespace, request.Session)
	if s.sandboxes[name] != nil {
		if tag != "" {
			return "", sandbox.ErrActorExists
		}
		return "", nil
	}
	uid := uuid.NewString()
	s.sandboxes[name] = &made{
		request: request, uid: uid, version: 1, state: sandbox.Asleep, created: time.Now(),
		runner: s.Runners.Runner(name), from: tag,
	}
	return uid, nil
}

func (s *Service) SetEgress(_ context.Context, name string, egress sandbox.Egress) error {
	return s.change(name, func(m *made) { m.request.Egress = egress })
}

func (s *Service) Sandbox(_ context.Context, name string) (sandbox.Sandbox, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.sandboxes[name]
	if m == nil {
		return sandbox.Sandbox{}, fmt.Errorf("sandbox %s: %w", name, sandbox.ErrNotFound)
	}
	// A starting sandbox becomes ready when it is read, unless slow is set.
	if m.state == sandbox.Starting && !s.slow {
		m.version++
		m.state = sandbox.Running
	}
	return s.seen(name, m), nil
}

func (s *Service) WalkSandboxes(ctx context.Context, atespaces []string, visit func(sandbox.Sandbox)) error {
	s.mu.Lock()
	var listed []sandbox.Sandbox
	for name, m := range s.sandboxes {
		if m.request.Atespace == "" || slices.Contains(atespaces, m.request.Atespace) {
			listed = append(listed, s.seen(name, m))
		}
	}
	s.mu.Unlock()
	for _, made := range listed {
		if err := ctx.Err(); err != nil {
			return err
		}
		visit(made)
	}
	return nil
}

// CreateAtespace creates the atespace of a space unless it exists.
func (s *Service) CreateAtespace(_ context.Context, atespace string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.atespaces[atespace] = true
	return nil
}

// DeleteAtespace deletes the atespace of a space, which must hold no
// sandboxes.
func (s *Service) DeleteAtespace(_ context.Context, atespace string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name, m := range s.sandboxes {
		if m.request.Atespace == atespace {
			return fmt.Errorf("atespace %s holds %s: %w", atespace, name, sandbox.ErrNotEmpty)
		}
	}
	delete(s.atespaces, atespace)
	return nil
}

// Atespace reports whether the atespace of a space exists.
func (s *Service) Atespace(atespace string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.atespaces[atespace]
}

func (s *Service) seen(name string, m *made) sandbox.Sandbox {
	return sandbox.Sandbox{Name: name, UID: m.uid, Version: m.version, LastAssignedGeneration: m.generation, Session: m.request.Session.String(), SourceTag: m.from, State: m.state, Message: m.message, Created: m.created}
}

// Resume wakes the sandbox up. It runs at once unless slow is set, which
// keeps it starting. A crashed sandbox is not woken up.
func (s *Service) Resume(_ context.Context, name string) (sandbox.Sandbox, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.sandboxes[name]
	switch {
	case m == nil:
		return sandbox.Sandbox{}, fmt.Errorf("sandbox %s: %w", name, sandbox.ErrNotFound)
	case m.state == sandbox.Crashed:
		return sandbox.Sandbox{}, fmt.Errorf("sandbox %s: %w", name, sandbox.ErrCrashed)
	case m.state != sandbox.Asleep:
		return s.seen(name, m), nil
	case m.operating > 0:
		m.operating--
		return sandbox.Sandbox{}, fmt.Errorf("sandbox %s: %w", name, sandbox.ErrOperating)
	case s.room > 0 && s.awake() >= s.room:
		return sandbox.Sandbox{}, fmt.Errorf("sandbox %s: %w", name, sandbox.ErrNoWorker)
	}
	m.version++
	m.woken++
	m.state = sandbox.Running
	if s.slow {
		m.state = sandbox.Starting
	}
	return s.seen(name, m), nil
}

// Operate makes the next attempts to wake, suspend or delete the sandbox
// return sandbox.ErrOperating.
func (s *Service) Operate(name string, attempts int) {
	s.change(name, func(m *made) { m.operating = attempts })
}

// Room makes the workers hold at most n sandboxes at once, or any number if n
// is 0: a sandbox that wakes up beyond them finds no worker with room.
func (s *Service) Room(n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.room = n
}

func (s *Service) WorkerPlaces(context.Context, string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.room == 0 {
		return 1<<31 - 1, nil
	}
	return s.room, nil
}

// awake counts the sandboxes that hold a place on a worker. The caller holds
// mu.
func (s *Service) awake() int {
	awake := 0
	for _, m := range s.sandboxes {
		if m.state == sandbox.Running || m.state == sandbox.Starting {
			awake++
		}
	}
	return awake
}

// Suspend puts the sandbox to sleep, which cuts off the event streams of its
// runner.
func (s *Service) Suspend(_ context.Context, name string, durable bool) (sandbox.Sandbox, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.sandboxes[name]
	if m == nil {
		return sandbox.Sandbox{}, sandbox.ErrNotFound
	}
	if m.operating > 0 {
		m.operating--
		return sandbox.Sandbox{}, sandbox.ErrOperating
	}
	if m.state == sandbox.Running {
		m.generation++
	}
	if durable {
		m.durable++
	}
	s.sleep(name, m)
	return s.seen(name, m), nil
}

// Revert puts the sandbox to sleep with a runner that has no turn.
func (s *Service) Revert(_ context.Context, name string) (sandbox.Sandbox, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.sandboxes[name]
	if m == nil {
		return sandbox.Sandbox{}, sandbox.ErrNotFound
	}
	m.message = ""
	s.sleep(name, m)
	m.runner = s.Runners.Runner(name)
	return s.seen(name, m), nil
}

// sleep cuts off the event streams of the sandbox's runner, which goes unless
// the snapshots keep the processes.
func (s *Service) sleep(name string, m *made) {
	m.version++
	m.state = sandbox.Asleep
	m.runner.Gone()
	if !s.keeps {
		m.runner = s.Runners.Runner(name)
	}
}

// KeepProcesses makes the snapshots keep the processes, as memory snapshots
// do: a sandbox that is put to sleep wakes up with its runner and the turn
// that the runner has.
func (s *Service) KeepProcesses() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keeps = true
}

// Delete deletes the sandbox, with its runner, if uid is empty
// or the sandbox's.
func (s *Service) Delete(_ context.Context, name, uid string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.sandboxes[name]; m != nil && (uid == "" || uid == m.uid) {
		if m.operating > 0 && uid != "" {
			m.operating--
			return sandbox.ErrOperating
		}
		m.runner.Gone()
		delete(s.sandboxes, name)
		delete(s.draining, name)
	}
	return nil
}

// Tag tags the snapshot of the sleeping sandbox, in its atespace.
func (s *Service) Tag(_ context.Context, name, tag string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.sandboxes[name]
	switch {
	case m == nil:
		return "", fmt.Errorf("sandbox %s: %w", name, sandbox.ErrNotFound)
	case m.state != sandbox.Asleep:
		return "", fmt.Errorf("tag sandbox %s: %w", name, sandbox.ErrOperating)
	}
	id := tag
	if m.request.Atespace != "" {
		id = m.request.Atespace + "/" + tag
	}
	s.tags[id] = name
	return id, nil
}

// CreateFrom creates the request's session's sandbox from the tag, asleep,
// with a runner that has no turn.
func (s *Service) CreateFrom(_ context.Context, request sandbox.Request, tag string) (string, error) {
	return s.create(request, tag)
}

// DeleteTag deletes the tag, if it exists.
func (s *Service) DeleteTag(_ context.Context, tag string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tags, tag)
	return nil
}

// Tags returns the IDs of the tags, each with the sandbox that it was taken
// of.
func (s *Service) Tags() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.tags)
}

// From returns the tag that the sandbox was created from, or "".
func (s *Service) From(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.sandboxes[name]; m != nil {
		return m.from
	}
	return ""
}

// Draining returns the sandboxes that Drain marked, while they run.
func (s *Service) Draining(context.Context, []string) ([]sandbox.Assignment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var assignments []sandbox.Assignment
	for name := range s.draining {
		if m := s.sandboxes[name]; m != nil && m.state == sandbox.Running {
			assignments = append(assignments, sandbox.Assignment{Name: name, UID: m.uid})
		}
	}
	return assignments, nil
}

// Runner returns a client of the sandbox's runner.
func (s *Service) Runner(name string) *sandbox.Runner {
	return sandbox.RunnerAt(s.server.URL + "/" + url.PathEscape(name))
}

func (s *Service) change(name string, change func(*made)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.sandboxes[name]
	if m == nil {
		return fmt.Errorf("sandbox %s: %w", name, sandbox.ErrNotFound)
	}
	change(m)
	return nil
}

// Made returns the request of each sandbox by name, with its latest egress.
func (s *Service) Made() map[string]sandbox.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	requests := map[string]sandbox.Request{}
	for name, m := range s.sandboxes {
		requests[name] = m.request
	}
	return requests
}

// Slow keeps woken sandboxes starting, as when the worker is slow to restore
// them. Slow(false) lets them run when they are next read.
func (s *Service) Slow(slow bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.slow = slow
}

// Age makes the sandbox older by the duration.
func (s *Service) Age(name string, by time.Duration) {
	_ = s.change(name, func(m *made) { m.created = m.created.Add(-by) })
}

// Restart replaces the sandbox's runner with one that has no turn, as when
// the sandbox crashed and was reverted and woken up again.
func (s *Service) Restart(name string) {
	_ = s.change(name, func(m *made) {
		m.runner.Gone()
		m.runner = s.Runners.Runner(name)
	})
}

// Crash makes the sandbox crash: its runner goes, and it does not run again
// until it is reverted.
func (s *Service) Crash(name, why string) {
	_ = s.change(name, func(m *made) {
		m.version++
		m.state, m.message = sandbox.Crashed, why
		m.runner.Gone()
		m.runner = s.Runners.Runner(name)
	})
}

// Drain marks the sandbox's worker as going away.
func (s *Service) Drain(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.draining[name] = true
}

// Lose deletes the sandbox, as if something else had deleted it.
func (s *Service) Lose(name string) {
	_ = s.Delete(context.Background(), name, "")
}

// UID returns the UID of the sandbox, or "" if there is no such sandbox.
func (s *Service) UID(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.sandboxes[name]; m != nil {
		return m.uid
	}
	return ""
}

// Terminate leaves the sandbox being deleted: lost, and still listed.
func (s *Service) Terminate(name string) {
	_ = s.change(name, func(m *made) { m.version++; m.state = sandbox.Lost })
}

// Woken returns how often the sandbox was woken up.
func (s *Service) Woken(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.sandboxes[name]; m != nil {
		return m.woken
	}
	return 0
}

// Durable returns how often the sandbox was put to sleep durably.
func (s *Service) Durable(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.sandboxes[name]; m != nil {
		return m.durable
	}
	return 0
}

// State returns the state of the sandbox without reading it, so that a
// starting sandbox stays starting.
func (s *Service) State(name string) sandbox.State {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.sandboxes[name]; m != nil {
		return m.state
	}
	return ""
}
