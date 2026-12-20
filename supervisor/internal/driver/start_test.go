package driver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/metrics"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/sandbox/sandboxtest"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

type stalledLookup struct {
	Sandboxes
	retry bool
}

func (s *stalledLookup) Sandbox(ctx context.Context, _ string) (sandbox.Sandbox, error) {
	if !s.retry {
		s.retry = true
		return sandbox.Sandbox{}, errors.New("sandbox service unavailable")
	}
	<-ctx.Done()
	return sandbox.Sandbox{}, ctx.Err()
}

func TestStartupDeadlinePreservesLastFailure(t *testing.T) {
	i, d, session := runningSandbox(t)
	d.sandboxes = &stalledLookup{Sandboxes: i.service}
	d.config.MaxStartup = 300 * time.Millisecond
	d.config.Sweep = time.Second
	turn := i.send(d, &session, "start")
	d.dispatch(t.Context())
	ended := i.ended(turn.ID)
	if !failed(ended, store.FailureStartup) || !strings.Contains(ended.Failure.Message, "sandbox service unavailable") {
		t.Fatalf("startup failure = %+v", ended.Failure)
	}
}

func TestLostSandboxStaysAttachedUntilDeleted(t *testing.T) {
	t.Parallel()
	i, d, session := runningSandbox(t)
	turn := i.send(d, &session, "start again")
	if at, err := i.store.DispatchTurn(ctx, turn.ID); err != nil || at.IsZero() {
		t.Fatalf("dispatch = %v, %v", at, err)
	}
	r := i.claim(d, turn.ID)
	i.service.Terminate(session.Sandbox)
	i.service.Operate(session.Sandbox, 1)
	if _, err := d.attempt(ctx, r); !errors.Is(err, sandbox.ErrOperating) {
		t.Fatalf("busy delete = %v", err)
	}
	if r.turn.SandboxUID != session.SandboxUID || i.sessionOf(session.ID).SandboxUID != session.SandboxUID {
		t.Fatal("forgot a sandbox before confirming its deletion")
	}
	if _, err := d.attempt(ctx, r); err == nil || errors.Is(err, sandbox.ErrOperating) {
		t.Fatalf("expected to retry with a new sandbox, got %v", err)
	}
	if r.turn.Sandbox != "" || i.sessionOf(session.ID).Sandbox != "" || i.service.UID(session.Sandbox) != "" {
		t.Fatal("the lost sandbox survived the retry")
	}
}

func TestLeaseLostDuringPreparation(t *testing.T) {
	i := install(t, func(c *Config) { c.Sweep = time.Minute })
	first := i.driverWithLog(i.log)
	turn := i.send(first, i.session(store.Agent{}), "run once")
	if at, err := i.store.DispatchTurn(ctx, turn.ID); err != nil || at.IsZero() {
		t.Fatalf("dispatch = %v, %v", at, err)
	}
	r := i.claim(first, turn.ID)
	name, err := first.provide(ctx, r, sandbox.Egress{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := i.service.Resume(ctx, name); err != nil {
		t.Fatal(err)
	}
	if err := i.log.Leave(ctx, turn.ID, r.follower.id); err != nil {
		t.Fatal(err)
	}
	// No other writer has taken over yet, so the DB version alone still matches.
	if _, err := first.prepare(ctx, r, i.service.Runner(name), 0, sandbox.Turn{}); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("start with an expired lease: %v", err)
	}
	if state := i.turn(turn.ID).State; state != store.TurnDispatching {
		t.Fatalf("state = %s, want dispatching", state)
	}
	second := i.driverWithLog(i.log)
	second.sweep(t.Context())
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("finished", finished)
	if ended := i.ended(turn.ID); ended.State != store.TurnCompleted || len(i.service.Given()) != 1 {
		t.Fatalf("ended = %+v, starts = %v", ended, i.service.Given())
	}
	i.left(second, turn.ID)
}

// Prepare and commit but stop before the first activation attempt.
func (i *installation) grant(d *Driver, r *run) store.Grant {
	i.t.Helper()
	name := r.turn.Sandbox
	if name == "" {
		var err error
		name, err = d.provide(ctx, r, sandbox.Egress{})
		if err != nil {
			i.t.Fatal(err)
		}
	}
	if _, err := i.service.Resume(ctx, name); err != nil {
		i.t.Fatal(err)
	}
	s, err := d.sandboxes.Runner(name).Prepare(ctx, r.owner(), sandbox.Turn{Prompt: []json.RawMessage{json.RawMessage(`{"type":"text","text":"hello"}`)}})
	if err != nil {
		i.t.Fatal(err)
	}
	g := store.Grant{SessionID: r.turn.SessionID, Sandbox: name, SandboxUID: r.turn.SandboxUID, ExecutionID: s.Execution.ExecutionID}
	if _, err := i.store.GrantTurn(ctx, r.follower.id, r.turn.Checkpoint, g, time.Minute); err != nil {
		i.t.Fatal(err)
	}
	r.turn.State, r.turn.ExecutionID = store.TurnRunning, g.ExecutionID
	return g
}

func TestHandoffAfterAuthorizationBeforeStart(t *testing.T) {
	i := install(t, func(c *Config) { c.Sweep = time.Minute })
	first := i.driverWithLog(i.log)
	turn := i.send(first, i.session(store.Agent{}), "do not resend")
	if at, err := i.store.DispatchTurn(ctx, turn.ID); err != nil || at.IsZero() {
		t.Fatalf("dispatch = %v, %v", at, err)
	}
	r := i.claim(first, turn.ID)
	i.grant(first, r)
	if err := i.log.Leave(ctx, turn.ID, r.follower.id); err != nil {
		t.Fatal(err)
	}
	// A new follower cannot distinguish this from a lost execution.
	second := i.driverWithLog(i.log)
	second.sweep(t.Context())
	i.eventually("the new follower checks the runner", func() bool {
		return i.turn(turn.ID).EndedAt != nil || len(i.service.Given()) > 0
	})
	if got := i.service.Activations(); got != 0 {
		t.Fatalf("successor sent %d activations", got)
	}
	if ended := i.ended(turn.ID); !failed(ended, store.FailureRunner) || ended.StartedAt != nil || !ended.OutcomeUnknown {
		t.Fatalf("unconfirmed start = %+v", ended)
	}
	i.left(second, turn.ID)
}

func TestRunnerLostBeforeFirstEvent(t *testing.T) {
	i := install(t)
	first, leave := i.supervisor()
	turn := i.send(first, i.session(store.Agent{}), "run once")
	given := i.service.Turn(t)
	leave()
	i.left(first, turn.ID)

	// The runner received the turn but never reported that its harness was ready.
	i.service.Restart(given.Sandbox)
	i.supervisor()
	i.eventually("the next Supervisor finds the turn missing", func() bool {
		return len(i.service.Given()) > 1 || i.turn(turn.ID).EndedAt != nil
	})
	if got := i.service.Given(); !slices.Equal(got, []string{given.ID}) {
		t.Fatalf("turn executed again: %v", got)
	}
	if ended := i.ended(turn.ID); !failed(ended, store.FailureRunner) || ended.StartedAt != nil || !ended.OutcomeUnknown {
		t.Fatalf("lost turn = %+v", ended)
	}
}

type startService struct {
	*sandboxtest.Service
	runner *sandbox.Runner
}

func (s startService) Runner(string) *sandbox.Runner {
	return s.runner
}

func TestRunnerActivationReplyLost(t *testing.T) {
	i := install(t)
	var attempts, inspections, prepares atomic.Int32
	target := i.service.Runners.Runner("actor")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		req.Body = io.NopCloser(bytes.NewReader(body))
		var cmd struct {
			Prepare         json.RawMessage
			Activate, Adopt *sandbox.Execution
		}
		if json.Unmarshal(body, &cmd) != nil {
			t.Error("bad command")
			return
		}
		switch {
		case cmd.Prepare != nil:
			if prepares.Add(1) == 1 {
				target.ServeHTTP(httptest.NewRecorder(), req)
				panic(http.ErrAbortHandler)
			}
		case cmd.Activate != nil:
			attempts.Add(1)
			saved, err := i.store.FollowTurn(ctx, cmd.Activate.Owner.TurnID)
			if err != nil || saved.State != store.TurnRunning || saved.ExecutionID != cmd.Activate.ExecutionID || saved.StartedAt != nil {
				t.Error("activation without grant")
			}
			target.ServeHTTP(httptest.NewRecorder(), req)
			panic(http.ErrAbortHandler)
		case cmd.Adopt != nil:
			if inspections.Add(1) == 1 {
				http.NotFound(w, req)
				return
			}
		}
		target.ServeHTTP(w, req)
	}))
	t.Cleanup(server.Close)
	d := New(i.config, startService{i.service, sandbox.RunnerAt(server.URL)}, i.store, i.events, metrics.New(nil))
	i.start(d)
	turn := i.send(d, i.session(store.Agent{}), "run once")
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("finished", finished)
	if ended := i.ended(turn.ID); ended.State != store.TurnCompleted || attempts.Load() != 1 || inspections.Load() < 2 || prepares.Load() != 2 {
		t.Fatalf("ended = %+v, prepares %d activations %d adoptions %d", ended, prepares.Load(), attempts.Load(), inspections.Load())
	}
}

func TestRunnerStartNeedsACommit(t *testing.T) {
	i := install(t)
	storetest.Exec(t, i.database, "alter table turns add constraint refuse_start check (state <> 'running')")
	d := i.driverWithLog(i.log)
	turn := i.send(d, i.session(store.Agent{}), "wait for the database")
	d.dispatch(t.Context())
	i.left(d, turn.ID)
	if got := i.service.Given(); len(got) != 0 || i.turn(turn.ID).EndedAt != nil {
		t.Fatalf("turn given or ended after failed write: %v", got)
	}
	storetest.Exec(t, i.database, "alter table turns drop constraint refuse_start")
	d.sweep(t.Context())
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("finished", finished)
	if ended := i.ended(turn.ID); ended.State != store.TurnCompleted {
		t.Fatalf("ended = %+v", ended)
	}
	i.left(d, turn.ID)
}

func TestWriterHandoffIgnoresLateTimeout(t *testing.T) {
	i := install(t, func(c *Config) { c.Sweep = time.Minute })
	first := i.driverWithLog(i.log)
	turn := i.send(first, i.session(store.Agent{}), "continue")
	first.dispatch(t.Context())
	given := i.service.Turn(t)
	old, err := i.store.FollowTurn(ctx, turn.ID)
	if err != nil {
		t.Fatal(err)
	}
	f := &follower{turnID: turn.ID, id: old.Checkpoint.WriterID}
	if err := i.log.Leave(ctx, turn.ID, f.id); err != nil {
		t.Fatal(err)
	}
	second := i.driverWithLog(i.log)
	second.sweep(t.Context())
	i.eventually("another writer takes over", func() bool {
		record, err := storetest.ReadRecord(ctx, i.store, turn.ID)
		return err == nil && record.Checkpoint.WriterID != f.id
	})
	first.giveUp(ctx, &run{turn: old, follower: f}, store.Failure{Reason: store.FailureTimedOut})
	if state := i.service.State(given.Sandbox); state != sandbox.Running {
		t.Fatalf("previous follower stopped the sandbox: %s", state)
	}
	first.renew(t.Context())
	i.left(first, turn.ID)
	given.Tell("started", started)
	given.Tell("finished", finished)
	if ended := i.ended(turn.ID); ended.State != store.TurnCompleted {
		t.Fatalf("ended = %+v", ended)
	}
	i.left(second, turn.ID)
}

// Drop the result of GrantTurn. Only the original caller still holds the
// pre-grant checkpoint and knows it has never attempted activation.
func TestLostGrantReply(t *testing.T) {
	for _, tc := range []string{"committed", "cancelled", "slept", "lease lost", "wrong execution"} {
		t.Run(tc, func(t *testing.T) {
			i := install(t, func(c *Config) { c.Sweep = time.Minute })
			d := i.driverWithLog(i.log)
			turn := i.send(d, i.session(store.Agent{}), "one")
			if _, err := i.store.DispatchTurn(ctx, turn.ID); err != nil {
				t.Fatal(err)
			}
			r := i.claim(d, turn.ID)
			g := i.grant(d, r)
			r.turn.State, r.turn.ExecutionID = store.TurnDispatching, uuid.Nil
			switch tc {
			case "cancelled":
				i.cancel(turn.ID, false)
			case "slept":
				i.service.KeepProcesses()
				if _, err := i.service.Suspend(ctx, g.Sandbox, true); err != nil {
					t.Fatal(err)
				}
				if _, err := i.service.Resume(ctx, g.Sandbox); err != nil {
					t.Fatal(err)
				}
			case "lease lost":
				if err := i.log.Leave(ctx, turn.ID, r.follower.id); err != nil {
					t.Fatal(err)
				}
			case "wrong execution":
				g.ExecutionID = uuid.New()
			}
			runner, err := d.activate(ctx, r, i.service.Runner(g.Sandbox), 0, g)
			want := 0
			if tc == "committed" {
				want = 1
			}
			if err != nil || (runner != nil) != (want == 1) || i.service.Activations() != want || len(i.service.Given()) != want {
				t.Fatalf("activated %v, err %v, calls %d, want %d", runner != nil, err, i.service.Activations(), want)
			}
		})
	}
}

func TestReplacementCannotReceiveGrantedCommands(t *testing.T) {
	i := install(t, func(c *Config) { c.Sweep = time.Minute })
	d := i.driverWithLog(i.log)
	session := i.session(store.Agent{})
	turn := i.send(d, session, "first")
	if _, err := i.store.DispatchTurn(ctx, turn.ID); err != nil {
		t.Fatal(err)
	}
	r := i.claim(d, turn.ID)
	g := i.grant(d, r)
	if err := i.log.Leave(ctx, turn.ID, r.follower.id); err != nil {
		t.Fatal(err)
	}
	i.service.Lose(g.Sandbox)
	if _, err := i.service.Create(ctx, sandbox.Request{Session: session.ID}); err != nil {
		t.Fatal(err)
	}
	i.send(d, session, "queued")
	d.sweep(t.Context())
	i.left(d, turn.ID)
	current := i.turn(turn.ID)
	if current.State != store.TurnRunning || !current.Quarantined || current.ExecutionID != g.ExecutionID || i.service.Woken(g.Sandbox) != 0 {
		t.Fatalf("replacement was used or turn released: %+v", current)
	}
	if _, err := i.store.RunningTurn(ctx, session.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("actor still authorized")
	}

	// A conditional delete can succeed without deleting a replacement.
	// Only a fresh observation of the original target can release the slot.
	blocked, err := i.store.FollowTurn(ctx, turn.ID)
	if err != nil || blocked.SandboxUID != g.SandboxUID || blocked.Failure == nil || blocked.Failure.Reason != store.FailureSandboxLost {
		t.Fatalf("quarantine target: %+v %v", blocked, err)
	}
	replacement := i.service.UID(g.Sandbox)
	if err := i.service.Delete(ctx, blocked.Sandbox, blocked.SandboxUID); err != nil {
		t.Fatal(err)
	}
	restarted := i.driverWithLog(i.log)
	restarted.sweep(t.Context())
	i.left(restarted, turn.ID)
	probed, err := i.store.FollowTurn(ctx, turn.ID)
	if err != nil || !probed.Quarantined || probed.Checkpoint != blocked.Checkpoint || i.service.UID(g.Sandbox) != replacement || replacement == "" {
		t.Fatalf("probe after conditional delete: %+v %v", probed, err)
	}
	next, err := i.store.NextTurns(ctx, 1)
	if err != nil || len(next) != 0 || len(i.service.Given()) != 0 {
		t.Fatalf("next: %v, %v", next, err)
	}
}

type replacedFork struct {
	*sandboxtest.Service
	child sandbox.Request
}

func (s *replacedFork) CreateFrom(ctx context.Context, child sandbox.Request, tag string) (string, error) {
	uid, err := s.Service.CreateFrom(ctx, child, tag)
	if err != nil {
		return "", err
	}
	s.child = child
	s.Lose(sandbox.ID(child.Atespace, child.Session))
	_, err = s.Create(ctx, child)
	return uid, err
}

func TestForkNeverBindsAReplacement(t *testing.T) {
	i, _, parent := forkOfOldSession(t)
	service := &replacedFork{Service: i.service}
	d := New(i.config, service, i.store, i.events, metrics.New(nil))
	if _, err := d.Fork(ctx, parent.ID, store.Person{}, nil); !errors.Is(err, errActorChanged) {
		t.Fatalf("fork with a replacement: %v", err)
	}
	name := sandbox.ID(service.child.Atespace, service.child.Session)
	if service.UID(name) == "" || service.Woken(name) != 0 || service.UID(parent.Sandbox) != parent.SandboxUID {
		t.Fatal("the replacement or the parent was disturbed")
	}
	if _, err := i.store.Session(ctx, service.child.Session); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("unverified fork was published: %v", err)
	}
}

func TestQueuedTurnNeverWakesAReplacement(t *testing.T) {
	i, d, session := forkOfOldSession(t)
	i.service.Lose(session.Sandbox)
	if _, err := i.service.Create(ctx, sandbox.Request{Session: session.ID}); err != nil {
		t.Fatal(err)
	}
	next := i.send(d, &session, "new turn")
	d.dispatch(t.Context())
	if !failed(i.ended(next.ID), store.FailureSandboxLost) || i.service.Woken(session.Sandbox) != 0 {
		t.Fatal("a queued turn used the replacement actor")
	}
}
