package driver

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/metrics"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

type mixedPool struct {
	Sandboxes
	large atomic.Bool
}

func (p *mixedPool) WorkerPlaces(ctx context.Context, harness string) (int, error) {
	if harness == "large" && !p.large.Load() {
		return 0, nil
	}
	return p.Sandboxes.WorkerPlaces(ctx, harness)
}

func TestWorkerRoomForDifferentHarnesses(t *testing.T) {
	i := install(t, func(c *Config) { c.Harnesses["large"] = c.Harnesses["opencode"] })
	i.service.Room(4)
	small, err := i.store.Agent(ctx, i.session(store.Agent{}).AgentID)
	if err != nil {
		t.Fatal(err)
	}
	large, err := i.store.CreateAgent(ctx, store.Agent{Name: "large", Harness: "large", Provider: small.Provider, Model: small.Model})
	if err != nil {
		t.Fatal(err)
	}
	d := i.driverWithLog(i.log)
	pool := &mixedPool{Sandboxes: i.service}
	d.sandboxes = pool
	alice := store.Person{Issuer: "test", Subject: "alice"}
	send := func(agent, session uuid.UUID) store.Turn {
		t.Helper()
		turn, err := d.Accept(ctx, store.Submission{AgentID: agent, SessionID: session, Message: sent("hello"), Sender: alice})
		if err != nil {
			t.Fatal(err)
		}
		return turn
	}
	complete := func(turn store.Turn) {
		t.Helper()
		r := i.service.Turn(t)
		if r.ID != turn.ID.String() {
			t.Fatalf("started %s, want %s", r.ID, turn.ID)
		}
		r.Tell("started", started)
		r.Tell("finished", finished)
		if i.ended(turn.ID).State != store.TurnCompleted {
			t.Fatal("turn did not complete")
		}
	}
	first := send(large.ID, uuid.Nil)
	second := send(small.ID, uuid.Nil)
	i.start(d)
	complete(second)
	if i.turn(first.ID).State != store.TurnQueued || i.sessionOf(first.SessionID).Sandbox != "" {
		t.Fatal("created an oversized sandbox before a suitable worker arrived")
	}
	pool.large.Store(true)
	d.Wake()
	complete(first)
	// Changing the template does not resize an existing sandbox.
	pool.large.Store(false)
	complete(send(large.ID, first.SessionID))
}

func TestWorkerRoomAcrossSupervisors(t *testing.T) {
	i := install(t)
	i.service.Room(4)
	agent := i.session(store.Agent{}).AgentID
	first, _ := i.supervisor()
	second := New(i.config, i.service, storetest.Open(t, i.database), i.events, metrics.New(nil))
	i.start(second)
	send := func(d *Driver, subject string) store.Turn {
		t.Helper()
		turn, err := d.Accept(ctx, store.Submission{AgentID: agent, SessionID: uuid.Nil, Message: sent("hello"), Sender: store.Person{Issuer: "issuer", Subject: subject}})
		if err != nil {
			t.Fatal(err)
		}
		return turn
	}
	for range 3 {
		turn := send(first, "alice")
		i.service.TurnWith(t, turn.ID.String()).Tell("started", started)
	}
	extra := send(first, "alice")
	for range 3 {
		send(second, "alice")
	}
	other := send(second, "bob")
	for until := time.Now().Add(3 * time.Second); i.turn(other.ID).State == store.TurnQueued; {
		if i.turn(extra.ID).State != store.TurnQueued {
			t.Fatal("Alice took all four workers while Bob waited")
		}
		if time.Now().After(until) {
			t.Fatal("Bob stayed queued behind Alice")
		}
		time.Sleep(5 * time.Millisecond)
	}
	r := i.service.TurnWith(t, other.ID.String())
	r.Tell("started", started)
	r.Tell("finished", finished)
	if i.ended(other.ID).State != store.TurnCompleted || i.turn(extra.ID).State != store.TurnQueued {
		t.Fatal("expected Bob to finish while Alice's fourth turn waits")
	}
}

func TestWorkspaceAndResumeShareWorkerPlaces(t *testing.T) {
	i, d, session := runningSandbox(t)
	i.service.Room(2)
	other := New(i.config, i.service, storetest.Open(t, i.database), i.events, metrics.New(nil))
	who := store.Person{Issuer: "test", Subject: "alice"}
	first, err := d.Workspace(ctx, session.ID, who)
	if err != nil {
		t.Fatal(err)
	}
	second, err := other.Workspace(ctx, session.ID, who)
	if err != nil {
		first.Close()
		t.Fatal(err)
	}
	first.Close()
	next := i.sendAs(d, session.AgentID, who).SessionID
	_, _, err = other.usePlace(ctx, who, next, "", true)
	second.Close()
	if !errors.Is(err, sandbox.ErrNoWorker) {
		t.Fatalf("resume took the last place: %v", err)
	}
	_, release, err := d.usePlace(ctx, who, next, "", true)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if ws, err := other.Workspace(ctx, session.ID, who); !errors.Is(err, sandbox.ErrNoWorker) {
		if ws != nil {
			ws.Close()
		}
		t.Fatalf("workspace took the last place: %v", err)
	}
}

func (i *installation) sendAs(d *Driver, agent uuid.UUID, sender store.Person) store.Turn {
	i.t.Helper()
	turn, err := d.Accept(ctx, store.Submission{AgentID: agent, Message: sent("new"), Sender: sender})
	if err != nil {
		i.t.Fatal(err)
	}
	return turn
}

func TestSleepingTurnReclaimsSenderPlace(t *testing.T) {
	t.Run("same supervisor", func(t *testing.T) { reclaimSenderPlace(t, false) })
	t.Run("handoff", func(t *testing.T) { reclaimSenderPlace(t, true) })
}

func reclaimSenderPlace(t *testing.T, handoff bool) {
	i := install(t, func(c *Config) {
		c.CancelGrace = time.Second
		c.Idle = 10 * time.Second
	})
	i.service.Room(2)
	i.service.KeepProcesses()
	d, stop := i.supervisor()
	agent := i.session(store.Agent{}).AgentID
	alice := store.Person{Issuer: "test", Subject: "alice"}
	first := i.sendAs(d, agent, alice)
	a := i.service.TurnWith(t, first.ID.String())
	a.Tell("started", started)
	a.Tell("approval.requested", asks)
	a.Tell("approval.requested", map[string]any{"id": "2", "options": asks["options"]})
	i.eventually("both approvals open", func() bool { return i.turn(first.ID).RecordedSeq == 3 })
	execution := i.turn(first.ID).ExecutionID
	second := i.sendAs(d, agent, alice)
	b := i.service.TurnWith(t, second.ID.String())
	b.Tell("started", started)
	b.Tell("approval.requested", asks)
	i.eventually("second turn waiting", func() bool { return i.turn(second.ID).WaitingSince != nil })
	idle, err := i.store.ReclaimableSandboxes(ctx, 8, alice)
	if err != nil || len(idle) != 1 || idle[0].SessionID != second.SessionID || i.service.State(a.Sandbox) != sandbox.Asleep {
		t.Fatalf("expected only the second sandbox to be reclaimable: %v, %v", idle, err)
	}
	if handoff {
		stop()
		i.start(New(i.config, i.service, storetest.Open(t, i.database), i.events, metrics.New(nil)))
	}

	// The second approval keeps MaxTurn paused while the first answer needs confirmation.
	i.answer(first.ID, "1", nil)
	i.eventually("first answer delivered", func() bool {
		if turn := i.turn(first.ID); turn.Quarantined || turn.EndedAt != nil {
			t.Fatalf("answers %d, quarantined %t, failure %v", a.AnswerCount(), turn.Quarantined, turn.Failure)
		}
		return a.AnswerCount() > 0
	})
	if id, option := a.Answered(t); id != "1" || option != "once" || i.service.State(b.Sandbox) != sandbox.Asleep {
		t.Fatalf("answer %s = %s, second sandbox %s", id, option, i.service.State(b.Sandbox))
	}
	a.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
	i.eventually("answer confirmed", func() bool { return i.turn(first.ID).RecordedSeq == 4 })
	s, err := storetest.ReadRecord(ctx, i.store, first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if s.Turn.ExecutionID != execution || i.service.Activations() != 2 || s.Clock.Deadline != nil ||
		s.Clock.Waiting == nil || len(s.Requests) != 2 || !s.Requests[0].Resolved || !s.Requests[1].Waiting() {
		t.Fatalf("lost the execution or its remaining question: %+v", s)
	}
}

func TestSleepingTurnReacquiresWorkerOnHandoff(t *testing.T) {
	i := install(t)
	i.service.Room(2)
	i.service.KeepProcesses()
	d, stop := i.supervisor()
	agent := i.session(store.Agent{}).AgentID
	alice := store.Person{Issuer: "test", Subject: "alice"}
	first := i.sendAs(d, agent, alice)
	g := i.service.TurnWith(t, first.ID.String())
	g.Tell("started", started)
	g.Tell("approval.requested", asks)
	i.eventually("waiting", func() bool { return i.turn(first.ID).WaitingSince != nil })
	execution := i.turn(first.ID).ExecutionID
	second := i.sendAs(d, agent, alice)
	active := i.service.TurnWith(t, second.ID.String())
	active.Tell("started", started)
	if i.sessionOf(first.SessionID).SandboxState != store.SandboxAsleep {
		t.Fatal("awake wait did not give up its place")
	}
	stop()
	d = New(i.config, i.service, storetest.Open(t, i.database), i.events, metrics.New(nil))
	i.start(d)
	i.answer(first.ID, "1", nil)
	probe := i.sendAs(d, agent, store.Person{Issuer: "test", Subject: "bob"})
	other := i.service.TurnWith(t, probe.ID.String())
	other.Tell("started", started)
	if state := i.service.State(g.Sandbox); state != sandbox.Asleep {
		t.Fatalf("restored over the limit: %s", state)
	}
	active.Tell("finished", finished)
	i.ended(second.ID)
	if id, option := g.Answered(t); id != "1" || option != "once" {
		t.Fatal(id, option)
	}
	g.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
	g.Tell("finished", finished)
	other.Tell("finished", finished)
	for _, id := range []uuid.UUID{first.ID, probe.ID} {
		if ended := i.ended(id); ended.State != store.TurnCompleted {
			t.Fatal(ended.State)
		}
	}
	// A takeover may resend a command before its confirmation arrives.
	// Check the executions and committed resolution across both Supervisors.
	saved, err := storetest.ReadRecord(ctx, i.store, first.ID)
	if err != nil || execution == uuid.Nil || saved.Turn.ExecutionID != execution || len(i.service.Given()) != 3 ||
		len(saved.Requests) != 1 || !saved.Requests[0].Resolved || saved.Requests[0].AnswerMessageID == "" {
		t.Fatalf("handoff from %s: execution %s, given %v, requests %+v, error %v", execution, saved.Turn.ExecutionID, i.service.Given(), saved.Requests, err)
	}
	// Resolving a request moves the choice into the public approval item.
	var approval struct {
		Option string                     `json:"option_id"`
		Answer struct{ MessageID string } `json:"answer"`
	}
	if len(saved.Items) != 1 || json.Unmarshal(saved.Items[0].Item, &approval) != nil ||
		approval.Option != "once" || approval.Answer.MessageID != saved.Requests[0].AnswerMessageID {
		t.Fatalf("saved approval: %+v", saved.Items)
	}
}

// What a turn waits for follows from the places that its sender has left,
// also between the attempts to place it.
func TestWaitsForSenderOrWorker(t *testing.T) {
	i := install(t, func(c *Config) { c.MaxActiveSessionsPerSender = 2 })
	i.service.Room(4)
	// Nothing dispatches by itself.
	d := New(i.config, i.service, i.store, i.events, metrics.New(nil))
	alice := store.Person{Issuer: "test", Subject: "alice"}
	agent := i.session(store.Agent{}).AgentID
	for n, want := range []string{v1.WaitsForWorker, v1.WaitsForWorker, v1.WaitsForSender} {
		turn, err := d.Accept(ctx, store.Submission{AgentID: agent, Message: sent("work"), Sender: alice})
		if err != nil {
			t.Fatal(err)
		}
		got, err := d.Waits(ctx, turn)
		if err != nil || got.For != want || (want == v1.WaitsForSender) != (len(got.Holders) == 2 && got.Limit == 2) {
			t.Fatalf("with %d places taken: %+v, %v", n, got, err)
		}
		if want == v1.WaitsForWorker {
			storetest.Dispatch(t, i.store)
			continue
		}
		// The limit is no reason once it is off.
		i.config.MaxActiveSessionsPerSender = 0
		unlimited := New(i.config, i.service, i.store, i.events, metrics.New(nil))
		if got, err := unlimited.Waits(ctx, turn); err != nil || got.For != v1.WaitsForWorker || got.Holders != nil {
			t.Fatalf("without a limit: %+v, %v", got, err)
		}
	}
}

func TestPlacementDoesNotHoldLocksAcrossCreate(t *testing.T) {
	bob := store.Person{Issuer: "test", Subject: "bob"}
	i, first, awake := runningSandboxAs(t, bob)
	i.service.Room(2)
	blocked := blockedCreation{i.service, make(chan uuid.UUID, 1), make(chan struct{})}
	first.sandboxes = blocked
	alice := store.Person{Issuer: "test", Subject: "alice"}
	spare := i.idleAs(alice)
	cold, err := first.Accept(ctx, store.Submission{AgentID: awake.AgentID, SessionID: uuid.Nil, Message: sent("cold"), Sender: alice})
	if err != nil {
		t.Fatal(err)
	}
	i.start(first)
	select {
	case <-blocked.called:
	case <-time.After(3 * time.Second):
		t.Fatal("create did not start")
	}
	defer close(blocked.resume)
	other := New(i.config, i.service, storetest.Open(t, i.database), i.events, metrics.New(nil))
	timed, cancel := context.WithTimeout(ctx, placing/2)
	defer cancel()
	if token, err := other.store.ReserveWorkerPlace(timed, alice, spare.ID, nil, 1, time.Minute); token != uuid.Nil || !errors.Is(err, store.ErrWorkerLimit) {
		t.Fatal("reservation during create", token, err)
	}
	if _, err := other.Accept(timed, store.Submission{AgentID: awake.AgentID, SessionID: cold.SessionID, Message: sent("next"), Sender: alice}); err != nil {
		t.Fatal(err)
	}
	ready, err := first.Accept(timed, store.Submission{AgentID: awake.AgentID, SessionID: awake.ID, Message: sent("warm"), Sender: bob})
	if err != nil {
		t.Fatal(err)
	}
	r := i.service.TurnWith(t, ready.ID.String())
	r.Tell("started", started)
	r.Tell("finished", finished)
	if i.ended(ready.ID).State != store.TurnCompleted || i.turn(cold.ID).State != store.TurnQueued {
		t.Fatal("warm turn had to wait for placement")
	}
}

func TestClosedWorkspacesLeaveRoomAcrossSupervisors(t *testing.T) {
	i := install(t, func(c *Config) { c.Sweep = Sweep })
	i.service.Room(4)
	a := i.driverWithLog(i.log)
	b := New(i.config, i.service, storetest.Open(t, i.database), i.events, metrics.New(nil))
	alice := store.Person{Issuer: "test", Subject: "alice"}
	bob := store.Person{Issuer: "test", Subject: "bob"}
	var sessions [4]uuid.UUID
	for j := range sessions {
		id := i.idle().ID
		if _, _, err := a.create(ctx, id, "", "opencode", sandbox.Egress{}); err != nil {
			t.Fatal(err)
		}
		sessions[j] = id
	}
	agent := i.session(store.Agent{}).AgentID
	for pass := range 3 {
		for _, id := range sessions {
			ws, err := a.Workspace(ctx, id, alice)
			if err != nil {
				t.Fatal(err)
			}
			ws.Close()
		}
		z, err := b.Accept(ctx, store.Submission{AgentID: agent, SessionID: uuid.Nil, Message: sent("probe"), Sender: bob})
		if err != nil {
			t.Fatal(err)
		}
		b.dispatch(t.Context())
		if i.turn(z.ID).State == store.TurnQueued {
			idle, err := b.store.IdleSandboxes(ctx, 4)
			t.Errorf("pass %d: Bob queued after Alice closed all four workspaces, reclaimable %d, error %v", pass, len(idle), err)
			if _, err := b.Cancel(ctx, z.ID, bob, ""); err != nil {
				t.Fatal(err)
			}
			continue
		}
		given := i.service.TurnWith(t, z.ID.String())
		given.Tell("started", started)
		given.Tell("finished", finished)
		if i.ended(z.ID).State != store.TurnCompleted {
			t.Fatal("probe did not complete")
		}
	}
}

// Whoever used a sandbox for a request keeps it, and gives it back at once,
// while that person's other requests wait for the database.
func TestReservationDuringBlockedRead(t *testing.T) {
	i, d, session := runningSandbox(t)
	d.store = storetest.Open(t, i.database+"?pool_max_conns=4")
	alice := store.Person{Issuer: "test", Subject: "alice"}
	asked := store.ByPerson(ctx, alice, time.Now)
	const lease = time.Second
	until := time.Now().Add(lease)
	token, err := d.store.ReserveWorkspace(asked, alice, session.ID, session.SandboxUID, 4, lease)
	if err != nil || token == uuid.Nil {
		t.Fatal(token, err)
	}
	waiting, release := storetest.Stall(t, i.database, "providers")
	read := make(chan error, 1)
	go func() {
		_, err := d.store.Providers(asked, uuid.Nil)
		read <- err
	}()
	for waiting() == 0 {
		time.Sleep(time.Millisecond)
	}
	p := keepReservation(asked, token, lease, until, d.store.RenewWorkerPlace)
	time.Sleep(lease + lease/5)
	if p.ctx.Err() != nil {
		t.Fatal("the reservation was lost")
	}
	if until, err := i.store.BeginSandboxSleep(ctx, session.ID, session.SandboxUID, time.Minute); err != nil || !until.IsZero() {
		t.Fatal("the sandbox can sleep while it is used", until, err)
	}
	start := time.Now()
	d.releasePlace(asked, p)
	if took := time.Since(start); took > time.Second {
		t.Errorf("gave it back after %v", took)
	}
	if until, err := i.store.BeginSandboxSleep(ctx, session.ID, session.SandboxUID, time.Minute); err != nil || until.IsZero() {
		t.Error("the sandbox is still in use", until, err)
	}
	release()
	if err := <-read; err != nil {
		t.Error(err)
	}
}

// Whoever needs room puts someone else's idle sandbox to sleep, and keeps it
// from its owner no longer than that takes. The database being busy with that
// person's other requests is no reason to.
func TestReclaimDuringBlockedRead(t *testing.T) {
	i, d, session := runningSandbox(t)
	d.store = storetest.Open(t, i.database+"?pool_max_conns=4")
	s := blockedSleep{i.service, make(chan string, 1), make(chan struct{})}
	d.sandboxes = s
	asked := store.ByPerson(ctx, store.Person{Issuer: "test", Subject: "alice"}, time.Now)
	made := make(chan bool, 1)
	go func() { made <- d.makeRoom(asked) }()
	s.expect(t, session.Sandbox)
	waiting, release := storetest.Stall(t, i.database, "providers")
	read := make(chan error, 1)
	go func() {
		_, err := d.store.Providers(asked, uuid.Nil)
		read <- err
	}()
	for waiting() == 0 {
		time.Sleep(time.Millisecond)
	}
	close(s.reply)
	select {
	case room := <-made:
		if !room {
			t.Error("made no room")
		}
	case <-time.After(storeTimeout):
		t.Error("still puts the sandbox to sleep")
	}
	if used, err := i.store.UseSandbox(ctx, session.ID, session.SandboxUID, time.Second); err != nil || !used {
		t.Error("its owner cannot use the sandbox", err)
	}
	if state := i.sessionOf(session.ID).SandboxState; state != store.SandboxAsleep {
		t.Error("the sandbox is recorded", state)
	}
	release()
	if err := <-read; err != nil {
		t.Error(err)
	}
}
