// Package sandboxtest provides an in-memory fake of the session sandboxes,
// with a fake runner in each.
package sandboxtest

import (
	"context"
	"errors"
	"fmt"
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

// Service implements driver.Sandboxes in memory, as sandbox.Client does with
// Substrate: see Contract. A sandbox is created asleep. One that is put to
// sleep wakes up with a runner that has no turn, unless KeepProcesses is
// called, and one that is reverted always does.
type Service struct {
	*runnertest.Runners
	// server serves the runner of each sandbox under /{name}/.
	server *httptest.Server

	mu        sync.Mutex
	sandboxes map[string]*made
	// slow holds up the calls that wake a sandbox up or put it to sleep until
	// it is closed, unless it is nil.
	slow chan struct{}
	// draining are the sandboxes whose workers go away.
	draining map[string]bool
	// room is how many sandboxes the workers hold at once, or 0 for any
	// number.
	room int
	// keeps makes the snapshots keep the processes.
	keeps bool
	// atespaces are the atespaces of spaces that exist.
	atespaces map[string]bool
}

type made struct {
	request    sandbox.Request
	uid        string
	version    int64
	generation int32
	state      sandbox.State
	message    string
	created    time.Time
	// woken counts the resumes, durable the durable suspensions, and cut the
	// calls for either that were cut short.
	woken, durable, cut int
	// operating counts operations that will find the sandbox busy.
	operating int
	// busy means that a call wakes the sandbox up or puts it to sleep.
	busy   bool
	runner *runnertest.Runner
}

// placed reports whether the sandbox holds a place on a worker.
func (m *made) placed() bool {
	return m.state == sandbox.Running || m.state == sandbox.Waking || m.state == sandbox.FallingAsleep
}

// New returns a Service without sandboxes.
func New(t testing.TB) *Service {
	s := &Service{
		Runners: runnertest.New(t), sandboxes: map[string]*made{}, draining: map[string]bool{}, atespaces: map[string]bool{},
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
	s.mu.Lock()
	defer s.mu.Unlock()
	if request.Atespace != "" && !s.atespaces[request.Atespace] {
		return "", fmt.Errorf("create sandbox in atespace %s, which does not exist", request.Atespace)
	}
	name := sandbox.ID(request.Atespace, request.Session)
	if s.sandboxes[name] != nil {
		return "", nil
	}
	uid := uuid.NewString()
	s.sandboxes[name] = &made{
		request: request, uid: uid, version: 1, state: sandbox.Asleep, created: time.Now(),
		runner: s.Runners.Runner(name),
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
	return sandbox.Sandbox{Name: name, UID: m.uid, Version: m.version, LastAssignedGeneration: m.generation, Session: m.request.Session.String(), State: m.state, Message: m.message, Created: m.created}
}

// Resume wakes the sandbox up, unless it has crashed. If its worker has begun
// to go away since an earlier call was cut short, the sandbox crashes.
func (s *Service) Resume(ctx context.Context, name string) (sandbox.Sandbox, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.sandboxes[name]
	if m != nil && m.state == sandbox.Running {
		return s.seen(name, m), nil
	}
	if err := s.take(ctx, name, m); err != nil {
		return sandbox.Sandbox{}, err
	}
	defer func() { m.busy = false }()
	if m.state == sandbox.FallingAsleep {
		if err := s.work(ctx, name, m); err != nil {
			return sandbox.Sandbox{}, err
		}
		s.sleep(name, m)
	}
	switch {
	case m.state == sandbox.Waking && s.draining[name]:
		m.version++
		m.state, m.message = sandbox.Crashed, "assigned worker is draining"
		return sandbox.Sandbox{}, fmt.Errorf("sandbox %s: %w", name, sandbox.ErrOperating)
	case m.state == sandbox.Asleep:
		if s.room > 0 && s.awake() >= s.room {
			return sandbox.Sandbox{}, fmt.Errorf("sandbox %s: %w", name, sandbox.ErrNoWorker)
		}
		delete(s.draining, name)
		m.version++
		m.woken++
		m.state = sandbox.Waking
	}
	if err := s.work(ctx, name, m); err != nil {
		return sandbox.Sandbox{}, err
	}
	m.version++
	m.state = sandbox.Running
	return s.seen(name, m), nil
}

// take claims the sandbox for a call that wakes it up or puts it to sleep.
// The caller holds mu, here and below.
func (s *Service) take(ctx context.Context, name string, m *made) error {
	why := ctx.Err()
	switch {
	case why != nil:
		// Such a call is not even sent.
	case m == nil:
		why = sandbox.ErrNotFound
	case m.busy:
		why = sandbox.ErrOperating
	case m.operating > 0:
		m.operating--
		why = sandbox.ErrOperating
	case m.state == sandbox.Crashed:
		why = sandbox.ErrCrashed
	case m.state == sandbox.Lost:
		why = errors.New("it is being deleted")
	default:
		m.busy = true
		return nil
	}
	return fmt.Errorf("sandbox %s: %w", name, why)
}

// work takes as long as the service is slow. The sandbox may crash, or be
// deleted, meanwhile.
func (s *Service) work(ctx context.Context, name string, m *made) error {
	slow, state := s.slow, m.state
	if slow == nil {
		return nil
	}
	s.mu.Unlock()
	var err error
	select {
	case <-slow:
	case <-ctx.Done():
		err = ctx.Err()
	}
	s.mu.Lock()
	switch {
	case err != nil:
		m.cut++
	case s.sandboxes[name] != m || m.state != state:
		err = errors.New("it is no longer there")
	default:
		return nil
	}
	return fmt.Errorf("sandbox %s: %w", name, err)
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

// awake counts the sandboxes that hold a place on a worker.
func (s *Service) awake() int {
	awake := 0
	for _, m := range s.sandboxes {
		if m.placed() {
			awake++
		}
	}
	return awake
}

// Suspend puts the sandbox to sleep, which cuts off the event streams of its
// runner, unless it is still waking up.
func (s *Service) Suspend(ctx context.Context, name string, durable bool) (sandbox.Sandbox, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.sandboxes[name]
	if err := s.take(ctx, name, m); err != nil {
		return sandbox.Sandbox{}, err
	}
	defer func() { m.busy = false }()
	switch m.state {
	case sandbox.Asleep:
		return s.seen(name, m), nil
	case sandbox.Waking:
		return sandbox.Sandbox{}, fmt.Errorf("sandbox %s: %w", name, sandbox.ErrOperating)
	case sandbox.Running:
		m.version++
		m.generation++
		m.state = sandbox.FallingAsleep
		m.runner.Gone()
	}
	if err := s.work(ctx, name, m); err != nil {
		return sandbox.Sandbox{}, err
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
	if m.state == sandbox.Waking || m.state == sandbox.FallingAsleep {
		return sandbox.Sandbox{}, fmt.Errorf("sandbox %s is not in a state to revert", name)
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
		if m.busy && uid != "" {
			return sandbox.ErrOperating
		}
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

// Draining returns the sandboxes that Drain marked, while they hold a place.
func (s *Service) Draining(context.Context, []string) ([]sandbox.Assignment, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var assignments []sandbox.Assignment
	for name := range s.draining {
		if m := s.sandboxes[name]; m != nil && m.placed() {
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

// Slow keeps sandboxes from getting awake, or asleep, until Slow(false).
func (s *Service) Slow(slow bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case slow && s.slow == nil:
		s.slow = make(chan struct{})
	case !slow && s.slow != nil:
		close(s.slow)
		s.slow = nil
	}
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

// Drain marks the sandbox's worker as going away. A sandbox that wakes up again
// has another worker.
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

// Cut returns how many calls to wake the sandbox up, or to put it to sleep,
// were cut short.
func (s *Service) Cut(name string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.sandboxes[name]; m != nil {
		return m.cut
	}
	return 0
}

// State returns the state of the sandbox, or "" if there is no such sandbox.
func (s *Service) State(name string) sandbox.State {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.sandboxes[name]; m != nil {
		return m.state
	}
	return ""
}
