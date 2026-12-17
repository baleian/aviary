package driver

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path"
	"slices"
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

func TestLeaseLostDuringPreparation(t *testing.T) {
	i := install(t, func(c *Config) { c.Sweep = time.Minute })
	first := i.driverWithLog(i.log)
	turn := i.send(first, i.session(store.Agent{}), "run once")
	if taken, err := i.store.DispatchTurn(ctx, turn.ID); err != nil || !taken {
		t.Fatalf("dispatch = %t, %v", taken, err)
	}
	r := i.claim(first, turn.ID)
	if err := i.log.Leave(ctx, turn.ID, r.follower.id); err != nil {
		t.Fatal(err)
	}
	// No other writer has taken over yet, so the DB version alone still matches.
	if err := first.authorizeStart(ctx, r); !errors.Is(err, store.ErrChanged) {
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

func TestHandoffAfterAuthorizationBeforeStart(t *testing.T) {
	i := install(t, func(c *Config) { c.Sweep = time.Minute })
	first := i.driverWithLog(i.log)
	turn := i.send(first, i.session(store.Agent{}), "do not resend")
	if taken, err := i.store.DispatchTurn(ctx, turn.ID); err != nil || !taken {
		t.Fatalf("dispatch = %t, %v", taken, err)
	}
	r := i.claim(first, turn.ID)
	name, err := first.provide(ctx, r, sandbox.Egress{})
	if err != nil {
		t.Fatal(err)
	}
	if err := i.service.Resume(ctx, name); err != nil {
		t.Fatal(err)
	}
	if err := first.authorizeStart(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := i.log.Leave(ctx, turn.ID, r.follower.id); err != nil {
		t.Fatal(err)
	}
	// A new follower cannot distinguish this from a lost execution.
	second := i.driverWithLog(i.log)
	second.sweep(t.Context())
	i.eventually("the new follower checks the runner", func() bool {
		return i.turn(turn.ID).EndedAt != nil || len(i.service.Given()) > 0
	})
	if got := i.service.Given(); len(got) > 0 {
		t.Fatalf("resent Start: %v", got)
	}
	if ended := i.ended(turn.ID); !failed(ended, store.FailureRunner) || ended.StartedAt != nil {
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
	if ended := i.ended(turn.ID); !failed(ended, store.FailureRunner) || ended.StartedAt != nil {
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

func TestRunnerStartReplyLost(t *testing.T) {
	i := install(t)
	var attempts atomic.Int32
	// Drop the HTTP reply after accepting the request. The same runner
	// can still stream the turn.
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.Method {
		case http.MethodPut:
			attempts.Add(1)
			id := uuid.MustParse(path.Base(req.URL.Path))
			saved, err := i.store.FollowTurn(ctx, id)
			if err != nil || saved.State != store.TurnRunning || saved.StartedAt != nil || saved.Checkpoint.WriterID == uuid.Nil {
				t.Errorf("Start without authorization: %+v, %v", saved, err)
			}
			panic(http.ErrAbortHandler)
		case http.MethodGet:
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "id: 1\nevent: started\ndata: {}\n\nid: 2\nevent: finished\ndata: {\"stop_reason\":\"end_turn\"}\n\n")
		}
	}))
	t.Cleanup(server.Close)
	service := startService{i.service, sandbox.RunnerAt(server.URL)}
	d := New(i.config, service, i.store, i.events, metrics.New(nil))
	i.start(d)
	turn := i.send(d, i.session(store.Agent{}), "run once")
	if ended := i.ended(turn.ID); ended.State != store.TurnCompleted || attempts.Load() != 1 {
		t.Fatalf("ended = %+v after %d starts", ended, attempts.Load())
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
		record, err := i.store.ReadTurnCheckpoint(ctx, turn.ID)
		return err == nil && record.Checkpoint.WriterID != f.id
	})
	first.giveUp(ctx, &run{turn: old, follower: f, sandbox: given.Sandbox}, store.Failure{Reason: store.FailureTimedOut})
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
