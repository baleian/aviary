package driver

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/events"
	memorylog "aviary/supervisor/events/memory"
	"aviary/supervisor/internal/credentials"
	"aviary/supervisor/internal/metrics"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/sandbox/runnertest"
	"aviary/supervisor/internal/sandbox/sandboxtest"
	"aviary/supervisor/store"
	memorystore "aviary/supervisor/store/memory"
)

var ctx = context.Background()

type installation struct {
	t       *testing.T
	store   *memorystore.Store
	log     *memorylog.Log
	events  *events.Streams
	service *sandboxtest.Service
	config  Config
}

// install returns an in-memory installation with the harness opencode.
func install(t *testing.T, changes ...func(*Config)) *installation {
	t.Helper()
	log := memorylog.New()
	i := &installation{t: t, store: memorystore.New(), log: log, events: events.New(log), service: sandboxtest.New(t)}
	i.config = Config{
		Harnesses:  map[string]sandbox.Harness{"opencode": {Image: "registry.example.com/opencode@sha256:0123"}},
		Hosts:      []sandbox.Host{{TLS: true, Name: "*", Port: 443}},
		MaxStartup: time.Minute,
		MaxTurn:    time.Hour,
		Sweep:      50 * time.Millisecond,
	}
	for _, change := range changes {
		change(&i.config)
	}
	return i
}

// supervisor starts a driver and returns it with a function that stops it.
// The driver stops at the end of the test at the latest.
func (i *installation) supervisor() (*Driver, func()) {
	running, stop := context.WithCancel(ctx)
	i.t.Cleanup(stop)
	driver := New(i.config, i.service, i.store, i.events, metrics.New(nil, nil))
	stopped := make(chan struct{})
	go func() {
		driver.Run(running)
		close(stopped)
	}()
	return driver, func() {
		stop()
		<-stopped
	}
}

// session creates a session of a new agent in a new project. The agent's
// model is a-model of a new provider.
func (i *installation) session(agent store.Agent) store.Session {
	i.t.Helper()
	project, err := i.store.CreateProject(ctx, store.Project{Slug: "project-" + uuid.NewString()})
	if err != nil {
		i.t.Fatal(err)
	}
	provider, err := i.store.CreateProvider(ctx, store.Provider{ID: uuid.New(), ProjectID: project.ID, Name: "models", URL: "https://models.example.com/v1/"})
	if err != nil {
		i.t.Fatal(err)
	}
	agent.Slug, agent.Harness, agent.Model = "agent", "opencode", store.Model{Provider: provider.ID, Name: "a-model"}
	made, err := i.store.CreateAgent(ctx, project.ID, agent)
	if err != nil {
		i.t.Fatal(err)
	}
	session, err := i.store.CreateSession(ctx, made.ID, uuid.Nil, "", nil)
	if err != nil {
		i.t.Fatal(err)
	}
	return session
}

func (i *installation) sessionOf(id uuid.UUID) store.Session {
	i.t.Helper()
	session, err := i.store.Session(ctx, id)
	if err != nil {
		i.t.Fatal(err)
	}
	return session
}

// send accepts the message as the session's next turn and wakes the driver.
func (i *installation) send(driver *Driver, session store.Session, text string) store.Turn {
	i.t.Helper()
	turn, err := driver.Accept(ctx, session.ID, uuid.Nil, store.Message{Text: text})
	if err != nil {
		i.t.Fatal(err)
	}
	driver.Wake()
	return turn
}

func (i *installation) turn(id uuid.UUID) store.Turn {
	i.t.Helper()
	turn, err := i.store.Turn(ctx, id)
	if err != nil {
		i.t.Fatal(err)
	}
	return turn
}

// sandbox returns the name of the session's sandbox, or "" if it has none.
func (i *installation) sandbox(session store.Session) string {
	i.t.Helper()
	session, err := i.store.Session(ctx, session.ID)
	if err != nil {
		i.t.Fatal(err)
	}
	return session.Sandbox
}

// told returns the types of the turn's events, as clients read them.
func (i *installation) told(turn uuid.UUID) []string {
	i.t.Helper()
	var types []string
	after := events.Start
	for {
		batch, err := i.events.Read(ctx, turn, after, time.Millisecond)
		if err != nil {
			i.t.Fatal(err)
		}
		if len(batch) == 0 {
			return types
		}
		for _, event := range batch {
			types = append(types, event.Type)
		}
		after = batch[len(batch)-1].ID
	}
}

// toldAll waits for the turn's last event, which the driver tells once it
// has recorded how the turn ended, and returns the types of the turn's
// events.
func (i *installation) toldAll(turn uuid.UUID) []string {
	i.t.Helper()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		told := i.told(turn)
		if (len(told) > 0 && events.IsLast(told[len(told)-1])) || time.Now().After(end) {
			return told
		}
	}
}

// ended waits for the turn to end and returns it.
func (i *installation) ended(id uuid.UUID) store.Turn {
	i.t.Helper()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if turn := i.turn(id); turn.EndedAt != nil {
			return turn
		}
		if time.Now().After(end) {
			i.t.Fatalf("turn did not end; events: %v", i.told(id))
		}
	}
}

// eventually waits until holds returns true.
func (i *installation) eventually(what string, holds func() bool) {
	i.t.Helper()
	for end := time.Now().Add(5 * time.Second); !holds(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			i.t.Fatalf("timed out waiting until %s", what)
		}
	}
}

func failed(turn store.Turn, reason string) bool {
	return turn.State == store.TurnFailed && turn.Failure != nil && turn.Failure.Reason == reason
}

var (
	started  = map[string]string{"harness_session_id": "s-1"}
	finished = map[string]string{"stop_reason": "end_turn"}
)

func TestATurnRunsInTheSandboxOfItsSession(t *testing.T) {
	i := install(t)
	driver, _ := i.supervisor()
	session := i.session(store.Agent{Instructions: "be kind"})
	turn := i.send(driver, session, "hello")

	given := i.service.Turn(t)
	if given.ID != turn.ID.String() || given.Text != "hello" || given.Instructions != "be kind" {
		t.Errorf("runner got %+v", given)
	}
	// The harness reaches the provider at its URL, and sends a placeholder in
	// place of its key.
	want := map[string]string{
		"AVIARY_LLM_BASE_URL": "https://models.example.com/v1",
		"AVIARY_LLM_MODEL":    "a-model",
		"AVIARY_LLM_API_KEY":  "aviary",
		"AVIARY_LLM_HEADERS":  "{}",
	}
	for name, value := range want {
		if given.Environment[name] != value {
			t.Errorf("harness env %s = %q, want %q", name, given.Environment[name], value)
		}
	}
	if len(given.Environment) != len(want) {
		t.Errorf("harness env = %v", given.Environment)
	}
	made := i.service.Made()[given.Sandbox]
	// The sandbox reaches the installation's hosts and the provider.
	reached := []sandbox.Host{{TLS: true, Name: "*", Port: 443}, {TLS: true, Name: "models.example.com", Port: 443}}
	if i.sandbox(session) != given.Sandbox || made.Session != session.ID || made.Harness != "opencode" ||
		!slices.Equal(made.Egress.Hosts, reached) || len(made.Egress.Secrets) != 0 {
		t.Errorf("session sandbox = %q, turn sandbox = %q, request = %+v", i.sandbox(session), given.Sandbox, made)
	}
	if state := i.sessionOf(session.ID).SandboxState; state != store.SandboxAwake {
		t.Errorf("recorded sandbox state = %q, want awake", state)
	}

	given.Tell("started", started)
	given.Tell("message.delta", map[string]string{"text": "hi"})
	given.Tell("finished", map[string]any{"stop_reason": "end_turn", "usage": map[string]int{"total_tokens": 7, "input_tokens": 5, "output_tokens": 2}})
	ended := i.ended(turn.ID)
	if ended.State != store.TurnCompleted || ended.StopReason == nil || *ended.StopReason != "end_turn" ||
		ended.Usage == nil || ended.Usage.TotalTokens != 7 || ended.StartedAt == nil {
		t.Errorf("ended turn = %+v", ended)
	}
	if told := i.toldAll(turn.ID); !slices.Equal(told, []string{events.TurnStarted, "message.delta", events.TurnCompleted}) {
		t.Errorf("events = %v", told)
	}

	next := i.send(driver, session, "and then")
	again := i.service.Turn(t)
	if again.Sandbox != given.Sandbox || again.ID != next.ID.String() || len(i.service.Made()) != 1 {
		t.Errorf("next turn sandbox = %q, sandboxes = %v", again.Sandbox, i.service.Made())
	}
	again.Tell("started", started)
	again.Tell("finished", finished)
	i.ended(next.ID)

	// The turn of another session runs in a sandbox of its own.
	plain := i.session(store.Agent{})
	i.send(driver, plain, "hello")
	if other := i.service.Turn(t); other.Sandbox == given.Sandbox {
		t.Errorf("other session's turn = %+v", other)
	}
}

func TestASessionWhoseSandboxIsGoneGetsANewOne(t *testing.T) {
	i := install(t)
	driver, _ := i.supervisor()
	session := i.session(store.Agent{})
	first := i.send(driver, session, "hello")
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("finished", finished)
	i.ended(first.ID)

	// The new sandbox gets the same name.
	i.service.Lose(given.Sandbox)
	second := i.send(driver, session, "are you there")
	again := i.service.Turn(t)
	if i.sandbox(session) != again.Sandbox || len(i.service.Made()) != 1 {
		t.Errorf("turn sandbox = %q, session sandbox = %q, sandboxes = %v", again.Sandbox, i.sandbox(session), i.service.Made())
	}
	again.Tell("started", started)
	again.Tell("finished", finished)
	if ended := i.ended(second.ID); ended.State != store.TurnCompleted {
		t.Errorf("ended turn = %+v", ended)
	}
}

func TestATurnWhoseSandboxIsLostFails(t *testing.T) {
	i := install(t)
	driver, _ := i.supervisor()
	// The sandbox is gone, or is being deleted.
	for _, lose := range []func(string){i.service.Lose, i.service.Terminate} {
		session := i.session(store.Agent{})
		turn := i.send(driver, session, "hello")
		given := i.service.Turn(t)
		given.Tell("started", started)
		i.eventually("the turn has started", func() bool { return i.turn(turn.ID).StartedAt != nil })

		lose(given.Sandbox)
		given.Cut()
		if ended := i.ended(turn.ID); !failed(ended, store.FailureSandboxLost) {
			t.Errorf("ended turn = %+v, failure = %+v", ended, ended.Failure)
		}
		if state := i.sessionOf(session.ID).SandboxState; state != store.SandboxLost {
			t.Errorf("recorded sandbox state = %q, want lost", state)
		}

		// The next turn gets a new sandbox.
		next := i.send(driver, session, "and then")
		again := i.service.Turn(t)
		if kept := i.sessionOf(session.ID); again.ID != next.ID.String() || kept.Sandbox != again.Sandbox || kept.SandboxState != store.SandboxAwake {
			t.Errorf("next turn = %+v, session sandbox = %q, recorded as %q", again, kept.Sandbox, kept.SandboxState)
		}
		if state := i.service.State(again.Sandbox); state != sandbox.Running {
			t.Errorf("state of the new sandbox = %s, want Running", state)
		}
	}
}

func TestAReadingThatIsCutOffGoesOn(t *testing.T) {
	i := install(t)
	driver, _ := i.supervisor()
	turn := i.send(driver, i.session(store.Agent{}), "hello")
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("message.delta", map[string]string{"text": "one"})
	i.eventually("the events are recorded", func() bool { return len(i.told(turn.ID)) == 2 })
	given.Cut()
	given.Tell("message.delta", map[string]string{"text": "two"})
	given.Cut()
	given.Tell("finished", finished)
	if ended := i.ended(turn.ID); ended.State != store.TurnCompleted {
		t.Errorf("ended turn = %+v", ended)
	}
	want := []string{events.TurnStarted, "message.delta", "message.delta", events.TurnCompleted}
	if told := i.toldAll(turn.ID); !slices.Equal(told, want) {
		t.Errorf("events = %v", told)
	}
}

func TestATurnThatDoesNotStartInTimeIsGivenUp(t *testing.T) {
	// The agent's harness is not configured.
	i := install(t, func(config *Config) {
		config.MaxStartup = 300 * time.Millisecond
		config.Harnesses = nil
	})
	driver, _ := i.supervisor()
	session := i.session(store.Agent{})
	turn := i.send(driver, session, "hello")
	ended := i.ended(turn.ID)
	if !failed(ended, store.FailureStartup) || !strings.Contains(ended.Failure.Message, "harness opencode is not configured") {
		t.Errorf("ended turn = %+v, failure = %+v", ended, ended.Failure)
	}
	if len(i.service.Made()) != 0 {
		t.Errorf("sandboxes = %v", i.service.Made())
	}

	// A harness that never starts the turn: its sandbox is put to sleep, and
	// the next turn wakes it.
	i = install(t, func(config *Config) { config.MaxStartup = 300 * time.Millisecond })
	driver, _ = i.supervisor()
	session = i.session(store.Agent{})
	turn = i.send(driver, session, "hello")
	given := i.service.Turn(t)
	if ended := i.ended(turn.ID); !failed(ended, store.FailureStartup) {
		t.Errorf("ended turn = %+v, failure = %+v", ended, ended.Failure)
	}
	if i.service.State(given.Sandbox) != sandbox.Asleep || i.sandbox(session) != given.Sandbox {
		t.Errorf("sandbox state = %s, session sandbox = %q", i.service.State(given.Sandbox), i.sandbox(session))
	}
	woken := i.service.Woken(given.Sandbox)
	next := i.send(driver, session, "again")
	again := i.service.Turn(t)
	if again.Sandbox != given.Sandbox || again.ID != next.ID.String() || i.service.Woken(given.Sandbox) != woken+1 {
		t.Errorf("next turn = %+v, sandbox woken %d times", again, i.service.Woken(given.Sandbox))
	}
}

func TestATurnThatRunsForTooLongIsGivenUp(t *testing.T) {
	i := install(t, func(config *Config) { config.MaxTurn = 300 * time.Millisecond })
	driver, _ := i.supervisor()
	session := i.session(store.Agent{})
	turn := i.send(driver, session, "hello")
	given := i.service.Turn(t)
	given.Tell("started", started)
	ended := i.ended(turn.ID)
	if !failed(ended, store.FailureTimedOut) || !strings.Contains(ended.Failure.Message, "300ms") {
		t.Errorf("ended turn = %+v, failure = %+v", ended, ended.Failure)
	}
	// The sandbox is put to sleep, and the session keeps it.
	if i.service.State(given.Sandbox) != sandbox.Asleep || i.sandbox(session) != given.Sandbox {
		t.Errorf("sandbox state = %s, session sandbox = %q", i.service.State(given.Sandbox), i.sandbox(session))
	}
	if told := i.toldAll(turn.ID); !slices.Equal(told, []string{events.TurnStarted, events.TurnFailed}) {
		t.Errorf("events = %v", told)
	}
}

// cancel cancels the turn as the API does, with or without announcing it.
func (i *installation) cancel(turn uuid.UUID, announce bool) {
	i.t.Helper()
	if _, _, err := i.store.CancelTurn(ctx, turn); err != nil {
		i.t.Fatal(err)
	}
	if announce {
		if err := i.events.AnnounceCancel(ctx, turn); err != nil {
			i.t.Fatal(err)
		}
	}
}

func TestATurnIsToldToStop(t *testing.T) {
	// The cancellation is announced, or found by a sweep.
	for _, announce := range []bool{true, false} {
		i := install(t)
		driver, _ := i.supervisor()
		turn := i.send(driver, i.session(store.Agent{}), "hello")
		given := i.service.Turn(t)
		given.Tell("started", started)
		i.cancel(turn.ID, announce)
		given.Stopped(t)
		given.Tell("finished", map[string]string{"stop_reason": "cancelled"})
		if ended := i.ended(turn.ID); ended.State != store.TurnCancelled {
			t.Errorf("ended turn = %+v", ended)
		}
		if i.service.State(given.Sandbox) != sandbox.Running {
			t.Errorf("sandbox state = %s, want Running", i.service.State(given.Sandbox))
		}
	}
}

func TestATurnThatDoesNotStopIsStopped(t *testing.T) {
	i := install(t, func(config *Config) { config.CancelGrace = 200 * time.Millisecond })
	driver, _ := i.supervisor()
	session := i.session(store.Agent{})
	turn := i.send(driver, session, "hello")
	given := i.service.Turn(t)
	given.Tell("started", started)
	i.cancel(turn.ID, true)
	given.Stopped(t)
	if ended := i.ended(turn.ID); ended.State != store.TurnCancelled {
		t.Errorf("ended turn = %+v", ended)
	}
	if i.service.State(given.Sandbox) != sandbox.Asleep || i.sandbox(session) != given.Sandbox {
		t.Errorf("sandbox state = %s, session sandbox = %q", i.service.State(given.Sandbox), i.sandbox(session))
	}
}

func TestATurnThatIsAskedToStopBeforeItsRunnerHasItIsNotRun(t *testing.T) {
	// The sandbox stays starting.
	i := install(t)
	i.service.Slow(true)
	driver, _ := i.supervisor()
	turn := i.send(driver, i.session(store.Agent{}), "hello")
	i.eventually("the turn is followed", func() bool { return i.turn(turn.ID).State == store.TurnRunning })
	i.cancel(turn.ID, true)
	if ended := i.ended(turn.ID); ended.State != store.TurnCancelled {
		t.Errorf("ended turn = %+v", ended)
	}
}

func TestAnotherSupervisorTakesUpATurn(t *testing.T) {
	i := install(t)
	first, leave := i.supervisor()
	session := i.session(store.Agent{})
	turn := i.send(first, session, "hello")
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("message.delta", map[string]string{"text": "one"})
	i.eventually("the events are recorded", func() bool { return len(i.told(turn.ID)) == 2 })

	// While no Supervisor follows the turn, the runner sends another event
	// and the turn is cancelled.
	leave()
	given.Tell("message.delta", map[string]string{"text": "two"})
	i.cancel(turn.ID, false)
	// The next Supervisor records the event and passes the cancellation on.
	second, _ := i.supervisor()
	i.eventually("the second supervisor records the event", func() bool { return len(i.told(turn.ID)) == 3 })
	given.Stopped(t)
	given.Tell("finished", map[string]string{"stop_reason": "cancelled"})
	if ended := i.ended(turn.ID); ended.State != store.TurnCancelled {
		t.Errorf("ended turn = %+v", ended)
	}
	want := []string{events.TurnStarted, "message.delta", "message.delta", events.TurnCancelled}
	if told := i.toldAll(turn.ID); !slices.Equal(told, want) {
		t.Errorf("events = %v", told)
	}
	// The turn was given once, and the session has one sandbox.
	if len(i.service.Made()) != 1 {
		t.Errorf("sandboxes = %v", i.service.Made())
	}
	next := i.send(second, session, "and then")
	if again := i.service.Turn(t); again.ID != next.ID.String() || again.Sandbox != given.Sandbox {
		t.Errorf("next turn = %+v", again)
	}
}

func TestATurnThatItsRunnerHasLostIsNotRunAgain(t *testing.T) {
	i := install(t)
	first, leave := i.supervisor()
	session := i.session(store.Agent{})
	turn := i.send(first, session, "hello")
	given := i.service.Turn(t)
	given.Tell("started", started)
	i.eventually("the turn has started", func() bool { return i.turn(turn.ID).StartedAt != nil })
	leave()

	// The runner restarts while no Supervisor follows the turn.
	i.service.Restart(given.Sandbox)
	i.supervisor()
	ended := i.ended(turn.ID)
	if !failed(ended, store.FailureRunner) || !strings.Contains(ended.Failure.Message, "no longer has the turn") {
		t.Errorf("ended turn = %+v, failure = %+v", ended, ended.Failure)
	}
	// The sandbox is kept, with its home.
	if i.sandbox(session) != given.Sandbox || len(i.service.Made()) != 1 {
		t.Errorf("session sandbox = %q, sandboxes = %v", i.sandbox(session), i.service.Made())
	}
}

// lose has the log lose what it has of the turn's events, as a log that keeps
// them in memory does when it starts again.
func (i *installation) lose(turn uuid.UUID) {
	i.t.Helper()
	if err := i.log.Expire(ctx, turn, 0); err != nil {
		i.t.Fatal(err)
	}
}

// said returns the items of the turn.
func (i *installation) said(turn uuid.UUID) []string {
	i.t.Helper()
	items, err := i.store.TurnItems(ctx, []uuid.UUID{turn})
	if err != nil {
		i.t.Fatal(err)
	}
	said := make([]string, len(items[turn]))
	for at, item := range items[turn] {
		said[at] = string(item)
	}
	return said
}

func TestATurnWhoseEventsTheLogLosesIsRecordedAgain(t *testing.T) {
	i := install(t)
	driver, _ := i.supervisor()
	session := i.session(store.Agent{})
	turn := i.send(driver, session, "hello")
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("message.delta", map[string]string{"text": "one "})
	i.eventually("the events are recorded", func() bool { return len(i.told(turn.ID)) == 2 })

	i.lose(turn.ID)
	given.Tell("message.delta", map[string]string{"text": "two"})
	given.Tell("finished", finished)
	if ended := i.ended(turn.ID); ended.State != store.TurnCompleted {
		t.Errorf("ended turn = %+v", ended)
	}
	// A client that follows the turn is told that its events come again, and
	// the turn has all that the agent said.
	want := []string{events.TurnRewound, events.TurnStarted, "message.delta", "message.delta", events.TurnCompleted}
	if told := i.toldAll(turn.ID); !slices.Equal(told, want) {
		t.Errorf("events = %v", told)
	}
	if said := i.said(turn.ID); !slices.Equal(said, []string{`{"type":"message","text":"one two"}`}) {
		t.Errorf("items = %v", said)
	}
	// The turn was given once, and the session takes its next message.
	next := i.send(driver, session, "and then")
	if again := i.service.Turn(t); again.ID != next.ID.String() || again.Sandbox != given.Sandbox {
		t.Errorf("next turn = %+v", again)
	}
}

// lacking is a log that tells when it lacks events of a turn.
type lacking struct {
	events.Log
	found func()
}

func (l lacking) Receive(ctx context.Context, turn uuid.UUID, seq uint64, eventType, data string) error {
	err := l.Log.Receive(ctx, turn, seq, eventType, data)
	if errors.Is(err, events.ErrGap) {
		l.found()
	}
	return err
}

func TestATurnThatItsRunnerHasLostKeepsWhatTheLogHasLeftOfIt(t *testing.T) {
	i := install(t)
	var sandboxName string
	var once sync.Once
	// The runner restarts as the log is found to lack events.
	i.events = events.New(lacking{Log: i.log, found: func() {
		once.Do(func() { i.service.Restart(sandboxName) })
	}})
	driver, _ := i.supervisor()
	turn := i.send(driver, i.session(store.Agent{}), "hello")
	given := i.service.Turn(t)
	sandboxName = given.Sandbox
	given.Tell("started", started)
	given.Tell("message.delta", map[string]string{"text": "one"})
	given.Tell("message.delta", map[string]string{"text": "two"})
	i.eventually("the events are recorded", func() bool { return len(i.told(turn.ID)) == 3 })

	// The log is left with the first two events.
	i.lose(turn.ID)
	if err := i.events.Receive(ctx, turn.ID, 1, events.TurnStarted, struct{}{}); err != nil {
		t.Fatal(err)
	}
	if err := i.events.Receive(ctx, turn.ID, 2, "message.delta", map[string]string{"text": "one"}); err != nil {
		t.Fatal(err)
	}
	given.Tell("message.delta", map[string]string{"text": "three"})
	ended := i.ended(turn.ID)
	if !failed(ended, store.FailureRunner) || !strings.Contains(ended.Failure.Message, "no longer has the turn") {
		t.Errorf("ended turn = %+v, failure = %+v", ended, ended.Failure)
	}
	want := []string{events.TurnStarted, "message.delta", events.TurnFailed}
	if told := i.toldAll(turn.ID); !slices.Equal(told, want) {
		t.Errorf("events = %v", told)
	}
	if said := i.said(turn.ID); !slices.Equal(said, []string{`{"type":"message","text":"one"}`}) {
		t.Errorf("items = %v", said)
	}
}

// taken is a log whose leases another Supervisor holds once by is closed.
type taken struct {
	events.Log
	by chan struct{}
}

func (l taken) Follow(ctx context.Context, turn, follower uuid.UUID, lease time.Duration) (bool, error) {
	select {
	case <-l.by:
		return false, nil
	default:
		return l.Log.Follow(ctx, turn, follower, lease)
	}
}

func TestATurnThatAnotherSupervisorHasTakenIsNotRecordedAgain(t *testing.T) {
	i := install(t)
	by := make(chan struct{})
	i.events = events.New(taken{Log: i.log, by: by})
	driver, _ := i.supervisor()
	turn := i.send(driver, i.session(store.Agent{}), "hello")
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("message.delta", map[string]string{"text": "one"})
	given.Tell("message.delta", map[string]string{"text": "two"})
	i.eventually("the events are recorded", func() bool { return len(i.told(turn.ID)) == 3 })

	// The log loses the turn, and another Supervisor takes the turn and
	// records its first event before this one learns of the loss.
	i.lose(turn.ID)
	close(by)
	if err := i.events.Receive(ctx, turn.ID, 1, events.TurnStarted, struct{}{}); err != nil {
		t.Fatal(err)
	}
	given.Tell("message.delta", map[string]string{"text": "three"})
	// This Supervisor leaves the turn to the other: what the other has
	// recorded stays, and the turn goes on.
	time.Sleep(10 * i.config.Sweep)
	if told := i.told(turn.ID); !slices.Equal(told, []string{events.TurnStarted}) {
		t.Errorf("events = %v", told)
	}
	if ended := i.turn(turn.ID); ended.EndedAt != nil {
		t.Errorf("turn = %+v", ended)
	}
}

// A runner that still runs a turn that the store records as ended, such as one
// that a snapshot kept, stops it when it is given the next turn, which then
// runs.
func TestARunnerStopsATurnThatWasLeftBehind(t *testing.T) {
	i := install(t)
	driver, _ := i.supervisor()
	session := i.session(store.Agent{})
	first := i.send(driver, session, "hello")
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("finished", finished)
	i.ended(first.ID)

	if err := i.service.Runner(given.Sandbox).Start(ctx, uuid.New(), sandbox.Turn{Text: "left behind"}); err != nil {
		t.Fatal(err)
	}
	behind := i.service.Turn(t)
	next := i.send(driver, session, "and then")
	behind.Stopped(t)
	behind.Tell("finished", map[string]string{"stop_reason": "cancelled"})
	then := i.service.Turn(t)
	if then.ID != next.ID.String() {
		t.Fatalf("the runner was given %s, want the next turn %s", then.ID, next.ID)
	}
	then.Tell("started", started)
	then.Tell("finished", finished)
	if ended := i.ended(next.ID); ended.State != store.TurnCompleted {
		t.Errorf("next turn = %+v, failure = %+v", ended, ended.Failure)
	}
}

func TestTwoSupervisorsMakeOneSandboxForASession(t *testing.T) {
	i := install(t)
	driver := New(i.config, i.service, i.store, i.events, metrics.New(nil, nil))
	session := i.session(store.Agent{})
	turn := i.send(driver, session, "hello")
	if _, err := i.store.DispatchTurn(ctx, turn.ID); err != nil {
		t.Fatal(err)
	}
	followed, err := i.store.FollowTurn(ctx, turn.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Both find the session without a sandbox and create one.
	var made [2]string
	for n := range made {
		if made[n], err = driver.provide(ctx, &run{turn: followed}, sandbox.Egress{}); err != nil {
			t.Fatal(err)
		}
	}
	if made[0] != made[1] || i.sandbox(session) != made[0] {
		t.Errorf("provided sandboxes = %v, session sandbox = %q", made, i.sandbox(session))
	}
	if sandboxes := i.service.Made(); len(sandboxes) != 1 || sandboxes[made[0]].Session != session.ID {
		t.Errorf("sandboxes = %v", sandboxes)
	}
}

func TestWhatARunnerTellsIsNotTakenAtItsWord(t *testing.T) {
	i := install(t)
	driver, _ := i.supervisor()
	session := i.session(store.Agent{})
	turn := i.send(driver, session, "hello")
	given := i.service.Turn(t)
	given.Tell("started", started)
	// An event that only the Supervisor may send, and an unknown one.
	given.Tell(events.TurnCompleted, map[string]string{"stop_reason": "end_turn"})
	given.Tell("something.new", map[string]string{})
	given.Tell("message.delta", map[string]string{"text": "hi"})
	i.eventually("the events are recorded", func() bool { return len(i.told(turn.ID)) == 2 })
	if state := i.turn(turn.ID).State; state != store.TurnRunning {
		t.Errorf("turn state = %s, want running", state)
	}
	// A failure reason that a runner may not report.
	given.Tell("failed", map[string]string{"reason": "timed_out", "message": "no"})
	ended := i.ended(turn.ID)
	if !failed(ended, store.FailureRunner) || ended.Failure.Message != "no" {
		t.Errorf("ended turn = %+v, failure = %+v", ended, ended.Failure)
	}
	if told := i.toldAll(turn.ID); !slices.Equal(told, []string{events.TurnStarted, "message.delta", events.TurnFailed}) {
		t.Errorf("events = %v", told)
	}
}

func TestASessionThatSleepsIsWokenForItsNextTurn(t *testing.T) {
	i := install(t)
	driver, stop := i.supervisor()
	session := i.session(store.Agent{})
	first := i.send(driver, session, "hello")
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("finished", finished)
	i.ended(first.ID)
	if err := i.service.Suspend(ctx, given.Sandbox, false); err != nil {
		t.Fatal(err)
	}

	// Another Supervisor wakes the sandbox for the session's next turn.
	stop()
	driver, _ = i.supervisor()
	woken := i.service.Woken(given.Sandbox)
	next := i.send(driver, session, "and then")
	again := i.service.Turn(t)
	if again.ID != next.ID.String() || again.Sandbox != given.Sandbox || i.service.Woken(given.Sandbox) != woken+1 {
		t.Errorf("next turn = %+v, sandbox woken %d times", again, i.service.Woken(given.Sandbox))
	}
	again.Tell("started", started)
	again.Tell("finished", finished)
	if ended := i.ended(next.ID); ended.State != store.TurnCompleted {
		t.Errorf("ended turn = %+v", ended)
	}
}

func TestASandboxThatIsNotWokenInTimeStaysWithItsSession(t *testing.T) {
	i := install(t, func(config *Config) { config.MaxStartup = time.Second })
	driver, _ := i.supervisor()
	session := i.session(store.Agent{})
	first := i.send(driver, session, "hello")
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("finished", finished)
	i.ended(first.ID)

	// The sandbox wakes slowly, as on a worker that is slow to restore it.
	// The turn never reaches it, so it is kept.
	if err := i.service.Suspend(ctx, given.Sandbox, false); err != nil {
		t.Fatal(err)
	}
	i.service.Slow(true)
	late := i.send(driver, session, "and then")
	if ended := i.ended(late.ID); !failed(ended, store.FailureStartup) {
		t.Errorf("ended turn = %+v, failure = %+v", ended, ended.Failure)
	}
	if i.sandbox(session) != given.Sandbox || len(i.service.Made()) != 1 {
		t.Errorf("sandboxes = %v, session sandbox = %q", i.service.Made(), i.sandbox(session))
	}

	i.service.Slow(false)
	next := i.send(driver, session, "again")
	if again := i.service.Turn(t); again.ID != next.ID.String() || again.Sandbox != given.Sandbox {
		t.Errorf("next turn = %+v", again)
	}
}

func TestASessionThatIsNotAtWorkIsPutToSleep(t *testing.T) {
	i := install(t, func(config *Config) {
		config.Idle = 300 * time.Millisecond
		// Sandboxes are looked at only every few sweeps.
		config.Sweep = 20 * time.Millisecond
	})
	driver, _ := i.supervisor()
	session := i.session(store.Agent{})
	first := i.send(driver, session, "hello")
	given := i.service.Turn(t)
	// A session with a running turn is not idle, however long the turn runs.
	given.Tell("started", started)
	time.Sleep(3 * i.config.Idle)
	if state := i.service.State(given.Sandbox); state != sandbox.Running {
		t.Fatalf("sandbox state during the turn = %s, want Running", state)
	}
	given.Tell("finished", finished)
	ended := i.ended(first.ID)
	i.eventually("the idle sandbox is put to sleep", func() bool {
		return i.service.State(given.Sandbox) == sandbox.Asleep
	})
	if idle := time.Since(*ended.EndedAt); idle < i.config.Idle {
		t.Errorf("sandbox put to sleep after only %s", idle)
	}
	i.eventually("the session records that its sandbox is asleep", func() bool {
		return i.sessionOf(session.ID).SandboxState == store.SandboxAsleep
	})

	woken := i.service.Woken(given.Sandbox)
	next := i.send(driver, session, "and then")
	again := i.service.Turn(t)
	if again.ID != next.ID.String() || again.Sandbox != given.Sandbox || i.service.Woken(given.Sandbox) != woken+1 {
		t.Errorf("next turn = %+v, sandbox woken %d times", again, i.service.Woken(given.Sandbox))
	}
	if state := i.sessionOf(session.ID).SandboxState; state != store.SandboxAwake {
		t.Errorf("recorded state of the woken sandbox = %q, want awake", state)
	}
}

// earlier is a sandbox service whose list was read before the sandboxes
// changed.
type earlier struct {
	*sandboxtest.Service
	listed []sandbox.Sandbox
}

func (e earlier) Sandboxes(context.Context) ([]sandbox.Sandbox, error) {
	return e.listed, nil
}

// A session records whether its sandbox is awake or asleep: what a Supervisor
// does to the sandbox, and what it finds that something else has done.
func TestASessionRecordsWhetherItsSandboxIsAsleep(t *testing.T) {
	i := install(t)
	driver := New(i.config, i.service, i.store, i.events, metrics.New(nil, nil))
	session := i.session(store.Agent{})
	name := sandbox.Name(session.ID)
	if err := i.service.Create(ctx, sandbox.Request{Session: session.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := i.store.SetSandbox(ctx, session.ID, "", name); err != nil {
		t.Fatal(err)
	}
	recorded := func(after, state string) {
		t.Helper()
		if kept := i.sessionOf(session.ID).SandboxState; kept != state {
			t.Errorf("after %s: recorded sandbox state = %q, want %q", after, kept, state)
		}
	}
	sleep := func() {
		t.Helper()
		if err := i.service.Suspend(ctx, name, false); err != nil {
			t.Fatal(err)
		}
	}

	// A sandbox is made asleep.
	driver.look(ctx)
	recorded("the sandbox was made", store.SandboxAsleep)
	// Something else wakes the sandbox and puts it to sleep.
	if err := i.service.Resume(ctx, name); err != nil {
		t.Fatal(err)
	}
	driver.look(ctx)
	recorded("something else woke the sandbox", store.SandboxAwake)
	sleep()
	driver.look(ctx)
	recorded("something else put the sandbox to sleep", store.SandboxAsleep)
	if err := i.service.Resume(ctx, name); err != nil {
		t.Fatal(err)
	}
	driver.look(ctx)
	recorded("something else woke the sandbox", store.SandboxAwake)

	// Another Supervisor puts the sandbox to sleep after this one has listed
	// the sandboxes. What the session records since then is kept.
	listed, err := i.service.Sandboxes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sleep()
	if err := i.store.SetSandboxState(ctx, session.ID, name, store.SandboxAsleep); err != nil {
		t.Fatal(err)
	}
	New(i.config, earlier{i.service, listed}, i.store, i.events, metrics.New(nil, nil)).look(ctx)
	recorded("a look at sandboxes that were listed earlier", store.SandboxAsleep)

	// A turn wakes the sandbox, and giving the turn up puts it to sleep.
	turn := i.send(driver, session, "hello")
	if _, err := i.store.DispatchTurn(ctx, turn.ID); err != nil {
		t.Fatal(err)
	}
	followed, err := i.store.FollowTurn(ctx, turn.ID)
	if err != nil {
		t.Fatal(err)
	}
	r := &run{turn: followed, sandbox: followed.Sandbox}
	if runner, err := driver.attempt(ctx, ctx, r, false); runner == nil || err != nil {
		t.Fatalf("attempt on a sleeping sandbox = %v, %v, want it woken and given the turn", runner, err)
	}
	recorded("a turn woke the sandbox", store.SandboxAwake)
	driver.giveUp(ctx, r, store.Failure{Reason: store.FailureRunner})
	recorded("the turn was given up", store.SandboxAsleep)
	if state := i.service.State(name); state != sandbox.Asleep {
		t.Errorf("sandbox state after the turn was given up = %s, want Asleep", state)
	}

	// A turn whose sandbox crashed is given up, which reverts the sandbox.
	turn = i.send(driver, session, "and then")
	if _, err := i.store.DispatchTurn(ctx, turn.ID); err != nil {
		t.Fatal(err)
	}
	if followed, err = i.store.FollowTurn(ctx, turn.ID); err != nil {
		t.Fatal(err)
	}
	r = &run{turn: followed, sandbox: followed.Sandbox, given: true}
	i.service.Crash(name, "out of memory")
	if runner, err := driver.attempt(ctx, ctx, r, true); runner != nil || err != nil || r.failure() == nil {
		t.Fatalf("attempt on a crashed sandbox = %v, %v, failure %v; want the turn given up", runner, err, r.failure())
	}
	driver.giveUp(ctx, r, *r.failure())
	recorded("a turn was given up after its sandbox crashed", store.SandboxAsleep)
	if state := i.service.State(name); state != sandbox.Asleep {
		t.Errorf("state of the crashed sandbox after its turn was given up = %s, want Asleep", state)
	}

	// The sandbox of an idle session is put to sleep.
	if err := i.service.Resume(ctx, name); err != nil {
		t.Fatal(err)
	}
	driver.look(ctx)
	recorded("something else woke the sandbox again", store.SandboxAwake)
	i.store.Age(time.Hour, turn.ID)
	i.config.Idle = time.Minute
	New(i.config, i.service, i.store, i.events, metrics.New(nil, nil)).look(ctx)
	recorded("the idle sandbox was put to sleep", store.SandboxAsleep)
	if state := i.service.State(name); state != sandbox.Asleep {
		t.Errorf("state of the idle sandbox = %s, want Asleep", state)
	}
}

// A session whose sandbox is gone records that it is lost, unless the session
// has a turn that has not ended.
func TestASessionRecordsThatItsSandboxIsLost(t *testing.T) {
	i := install(t)
	driver := New(i.config, i.service, i.store, i.events, metrics.New(nil, nil))
	session := i.session(store.Agent{})
	name := sandbox.Name(session.ID)
	create := func() {
		t.Helper()
		if err := i.service.Create(ctx, sandbox.Request{Session: session.ID}); err != nil {
			t.Fatal(err)
		}
	}
	recorded := func(after, state string) {
		t.Helper()
		if kept := i.sessionOf(session.ID); kept.Sandbox != name || kept.SandboxState != state {
			t.Errorf("after %s: session sandbox = %q, recorded as %q, want %q recorded as %q", after, kept.Sandbox, kept.SandboxState, name, state)
		}
	}
	create()
	if _, err := i.store.SetSandbox(ctx, session.ID, "", name); err != nil {
		t.Fatal(err)
	}

	// The sandbox was created after this Supervisor listed the sandboxes.
	New(i.config, earlier{i.service, nil}, i.store, i.events, metrics.New(nil, nil)).look(ctx)
	recorded("a look at sandboxes that were listed before the session's was created", store.SandboxAsleep)

	// A queued turn has not ended.
	turn := i.send(driver, session, "hello")
	i.service.Lose(name)
	driver.look(ctx)
	recorded("the sandbox was deleted while a turn had not ended", store.SandboxAsleep)
	i.cancel(turn.ID, false)
	driver.look(ctx)
	recorded("the sandbox was deleted", store.SandboxLost)
	// A sandbox that is recorded as it is found is not read again.
	settled := New(i.config, unread{i.service, t}, i.store, i.events, metrics.New(nil, nil))
	settled.look(ctx)

	// The sandbox is there again, made asleep.
	create()
	driver.look(ctx)
	recorded("the sandbox was created again", store.SandboxAsleep)
	settled.look(ctx)

	// A turn is given up for another reason when its sandbox is gone.
	turn = i.send(driver, session, "and then")
	if _, err := i.store.DispatchTurn(ctx, turn.ID); err != nil {
		t.Fatal(err)
	}
	followed, err := i.store.FollowTurn(ctx, turn.ID)
	if err != nil {
		t.Fatal(err)
	}
	r := &run{turn: followed, sandbox: followed.Sandbox}
	r.give()
	i.service.Lose(name)
	driver.giveUp(ctx, r, store.Failure{Reason: store.FailureTimedOut})
	recorded("a turn was given up without its sandbox", store.SandboxLost)
	if ended := i.turn(turn.ID); !failed(ended, store.FailureTimedOut) {
		t.Errorf("turn given up without its sandbox = %+v, failure = %+v", ended, ended.Failure)
	}

	create()
	driver.look(ctx)
	i.service.Terminate(name)
	driver.look(ctx)
	recorded("the sandbox began to be deleted", store.SandboxLost)
}

// unread is a sandbox service that fails the test if a single sandbox is
// read.
type unread struct {
	*sandboxtest.Service
	t *testing.T
}

func (u unread) Sandbox(_ context.Context, name string) (sandbox.Sandbox, error) {
	u.t.Errorf("sandbox %s was read", name)
	return sandbox.Sandbox{}, errors.New("not to be read")
}

// stuck is a sandbox service that cannot delete sandboxes.
type stuck struct {
	*sandboxtest.Service
}

func (stuck) Delete(context.Context, string, string) error {
	return errors.New("the cluster does not answer")
}

func TestTheSandboxOfASessionThatHasEndedIsDeleted(t *testing.T) {
	i := install(t)
	driver := New(i.config, i.service, i.store, i.events, metrics.New(nil, nil))
	// housed returns a new session with a sandbox.
	housed := func() (store.Session, string) {
		t.Helper()
		session := i.session(store.Agent{})
		if err := i.service.Create(ctx, sandbox.Request{Session: session.ID}); err != nil {
			t.Fatal(err)
		}
		if _, err := i.store.SetSandbox(ctx, session.ID, "", sandbox.Name(session.ID)); err != nil {
			t.Fatal(err)
		}
		return session, sandbox.Name(session.ID)
	}
	there := func(name string) bool {
		_, there := i.service.Made()[name]
		return there
	}

	// The sandbox cannot be deleted when the session is ended, nor later.
	session, name := housed()
	failing := New(i.config, stuck{i.service}, i.store, i.events, metrics.New(nil, nil))
	if ended, err := failing.EndSession(ctx, session.ID); err == nil || ended.EndedAt == nil {
		t.Fatalf("EndSession = %+v, %v, want the ended session and an error", ended, err)
	}
	failing.look(ctx)
	if kept := i.sessionOf(session.ID); kept.EndedAt == nil || kept.Sandbox != name || !there(name) {
		t.Fatalf("ended session = %+v, its sandbox is there: %t; want it to keep the sandbox that was not deleted", kept, there(name))
	}
	driver.look(ctx)
	if kept := i.sandbox(session); kept != "" || there(name) {
		t.Errorf("after a look, the ended session has sandbox %q, and the sandbox is there: %t; want neither", kept, there(name))
	}

	// The sandbox was deleted, and the session still records it.
	session, name = housed()
	if _, err := i.store.EndSession(ctx, session.ID, ""); err != nil {
		t.Fatal(err)
	}
	i.service.Lose(name)
	driver.look(ctx)
	if kept := i.sessionOf(session.ID); kept.Sandbox != "" || kept.SandboxState != "" {
		t.Errorf("ended session whose sandbox is gone has sandbox %q, recorded as %q; want none", kept.Sandbox, kept.SandboxState)
	}

	// The sandbox of a session that has not ended is kept.
	session, name = housed()
	driver.look(ctx)
	if kept := i.sandbox(session); kept != name || !there(name) {
		t.Errorf("session that has not ended has sandbox %q, and the sandbox is there: %t; want it kept", kept, there(name))
	}
}

// asks is the data of an approval.requested event.
var asks = map[string]any{"id": "1", "options": []map[string]string{{"id": "once", "kind": "allow_once", "name": "Once"}}}

func TestATurnThatWaitsForAPersonGoesOnWhenItIsToldSomething(t *testing.T) {
	// The request is answered, or the turn is cancelled.
	for _, answered := range []bool{true, false} {
		i := install(t)
		driver, _ := i.supervisor()
		turn := i.send(driver, i.session(store.Agent{}), "hello")
		given := i.service.Turn(t)
		given.Tell("started", started)
		given.Tell("approval.requested", asks)
		i.eventually("the request is recorded", func() bool { return len(i.told(turn.ID)) == 2 })

		if answered {
			if kept, err := i.store.AnswerApproval(ctx, turn.ID, "1", "once", uuid.Nil); err != nil || !kept {
				t.Fatalf("AnswerApproval = %t, %v", kept, err)
			}
			if err := i.events.AnnounceAnswer(ctx, turn.ID); err != nil {
				t.Fatal(err)
			}
			if request, option := given.Answered(t); request != "1" || option != "once" {
				t.Errorf("answered request %q with option %q", request, option)
			}
			given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
			given.Tell("finished", finished)
		} else {
			i.cancel(turn.ID, true)
			given.Stopped(t)
			given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "cancelled"})
			given.Tell("finished", map[string]string{"stop_reason": "cancelled"})
		}
		ended := i.ended(turn.ID)
		if answered != (ended.State == store.TurnCompleted) || !answered != (ended.State == store.TurnCancelled) {
			t.Errorf("ended turn = %+v", ended)
		}
		want := []string{events.TurnStarted, "approval.requested", "approval.resolved", events.TurnCompleted}
		if !answered {
			want[3] = events.TurnCancelled
		}
		if told := i.toldAll(turn.ID); !slices.Equal(told, want) {
			t.Errorf("events = %v", told)
		}
	}
}

func TestASandboxThatItsSessionDoesNotHaveIsDeleted(t *testing.T) {
	i := install(t)
	driver, _ := i.supervisor()
	session := i.session(store.Agent{})
	turn := i.send(driver, session, "hello")
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("finished", finished)
	i.ended(turn.ID)

	// stray creates a session's sandbox as a Supervisor that stops before
	// recording it would.
	stray := func(session uuid.UUID) string {
		if err := i.service.Create(ctx, sandbox.Request{Session: session}); err != nil {
			t.Fatal(err)
		}
		return sandbox.Name(session)
	}
	left, young := stray(i.session(store.Agent{}).ID), stray(i.session(store.Agent{}).ID)
	// The sandbox of a session that the store does not know.
	foreign := stray(uuid.New())
	for _, name := range []string{given.Sandbox, left, foreign} {
		i.service.Age(name, time.Hour)
	}
	i.eventually("the orphaned sandbox is deleted", func() bool {
		_, there := i.service.Made()[left]
		return !there
	})
	made := i.service.Made()
	for what, name := range map[string]string{"the session's sandbox": given.Sandbox, "the young sandbox": young, "the unknown session's sandbox": foreign} {
		if _, there := made[name]; !there {
			t.Errorf("%s was deleted", what)
		}
	}

	// A session got its sandbox after a Supervisor read the sessions.
	New(i.config, i.service, before{Store: i.store}, i.events, metrics.New(nil, nil)).look(ctx)
	if _, there := i.service.Made()[given.Sandbox]; !there {
		t.Error("the sandbox that its session got after the sessions were read was deleted")
	}
}

// before is a store whose sessions with a sandbox were read before any
// session had one.
type before struct {
	store.Store
}

func (before) SessionsWithSandbox(context.Context) ([]store.Session, error) {
	return nil, nil
}

func TestATurnWhoseSandboxIsPutToSleepFails(t *testing.T) {
	i := install(t)
	driver, _ := i.supervisor()
	session := i.session(store.Agent{})
	turn := i.send(driver, session, "hello")
	given := i.service.Turn(t)
	given.Tell("started", started)
	i.eventually("the turn has started", func() bool { return i.turn(turn.ID).StartedAt != nil })

	// The snapshot does not keep the turn: the woken runner has lost it.
	if err := i.service.Suspend(ctx, given.Sandbox, false); err != nil {
		t.Fatal(err)
	}
	ended := i.ended(turn.ID)
	if !failed(ended, store.FailureRunner) || !strings.Contains(ended.Failure.Message, "no longer has the turn") {
		t.Errorf("ended turn = %+v, failure = %+v", ended, ended.Failure)
	}
	// The session continues in the same sandbox.
	next := i.send(driver, session, "and then")
	if again := i.service.Turn(t); again.ID != next.ID.String() || again.Sandbox != given.Sandbox {
		t.Errorf("next turn = %+v", again)
	}
}

func TestASessionThatIsNotUsedForLongerThanRetentionEnds(t *testing.T) {
	i := install(t, func(config *Config) {
		config.Retention = time.Hour
		// Sandboxes are looked at only every few sweeps.
		config.Sweep = 20 * time.Millisecond
	})
	driver, _ := i.supervisor()
	session := i.session(store.Agent{})
	first := i.send(driver, session, "hello")
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("finished", finished)
	i.ended(first.ID)

	// If the sandbox is lost sooner, the session continues in a new one.
	i.service.Lose(given.Sandbox)
	second := i.send(driver, session, "are you there")
	again := i.service.Turn(t)
	if again.ID != second.ID.String() {
		t.Errorf("turn = %+v", again)
	}
	again.Tell("started", started)
	again.Tell("finished", finished)
	i.ended(second.ID)

	// Two hours later, the session ends, and its sandbox is deleted.
	i.store.Age(2*time.Hour, first.ID, second.ID)
	i.eventually("the session has ended", func() bool { return i.sessionOf(session.ID).EndedAt != nil })
	if reason := i.sessionOf(session.ID).EndReason; reason != store.EndExpired {
		t.Errorf("end reason of the session = %q, want expired", reason)
	}
	if _, err := driver.Accept(ctx, session.ID, uuid.Nil, store.Message{Text: "once more"}); !errors.Is(err, store.ErrSessionEnded) {
		t.Errorf("Accept on an ended session = %v, want ErrSessionEnded", err)
	}
	if len(i.service.Made()) != 0 || len(i.service.Given()) != 2 {
		t.Errorf("sandboxes = %v, given turns = %v", i.service.Made(), i.service.Given())
	}
}

// A message that comes after Retention, to a session whose sandbox is gone,
// fails and ends the session if no look has ended it yet.
func TestAMessageAfterRetentionEndsASessionWhoseSandboxIsGone(t *testing.T) {
	i := install(t, func(config *Config) {
		config.Retention = time.Hour
		// No look at the sandboxes ends the session first.
		config.Sweep = time.Hour
	})
	driver, _ := i.supervisor()
	session := i.session(store.Agent{})
	first := i.send(driver, session, "hello")
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("finished", finished)
	i.ended(first.ID)

	i.store.Age(2*time.Hour, first.ID)
	i.service.Lose(given.Sandbox)
	second := i.send(driver, session, "are you there")
	const why = "the session's previous message is older than 1h0m0s and its sandbox is gone: the session has ended"
	if ended := i.ended(second.ID); !failed(ended, store.FailureSessionExpired) || ended.Failure.Message != why {
		t.Errorf("turn after Retention = %+v, failure = %+v", ended, ended.Failure)
	}
	// The driver ends the session once it has ended the turn.
	i.eventually("the session has ended", func() bool { return i.sessionOf(session.ID).EndedAt != nil })
	if kept := i.sessionOf(session.ID); kept.EndReason != store.EndExpired {
		t.Errorf("session = %+v, want it ended as expired", kept)
	}
}

// A session ends at the first look at the sandboxes after Retention, whether
// its sandbox is there or lost.
func TestASessionEndsAfterRetention(t *testing.T) {
	i := install(t, func(config *Config) { config.Retention = time.Hour })
	// ran returns a session that has run a turn, with the turn and the name of
	// the sandbox.
	ran := func() (store.Session, uuid.UUID, string) {
		t.Helper()
		driver, stop := i.supervisor()
		defer stop()
		session := i.session(store.Agent{})
		turn := i.send(driver, session, "hello")
		given := i.service.Turn(t)
		given.Tell("started", started)
		given.Tell("finished", finished)
		i.ended(turn.ID)
		return session, turn.ID, given.Sandbox
	}
	driver := New(i.config, i.service, i.store, i.events, metrics.New(nil, nil))
	expired := func(session store.Session) bool {
		kept := i.sessionOf(session.ID)
		return kept.EndedAt != nil && kept.EndReason == store.EndExpired && kept.Sandbox == ""
	}

	// The sandbox is there.
	session, turn, name := ran()
	driver.look(ctx)
	if expired(session) {
		t.Fatal("a session that was used lately expired")
	}
	i.store.Age(2*time.Hour, turn)
	driver.look(ctx)
	if _, there := i.service.Made()[name]; !expired(session) || there {
		t.Errorf("session not used for longer than Retention = %+v, its sandbox is there: %t; want it ended as expired, without a sandbox", i.sessionOf(session.ID), there)
	}

	// A sandbox that is gone sooner is lost. Its session ends once it has not
	// been used for Retention.
	session, turn, name = ran()
	i.service.Lose(name)
	driver.look(ctx)
	if kept := i.sessionOf(session.ID); kept.EndedAt != nil || kept.SandboxState != store.SandboxLost {
		t.Errorf("session whose sandbox is gone early = %+v, want it to go on with its sandbox recorded as lost", kept)
	}
	i.store.Age(2*time.Hour, turn)
	driver.look(ctx)
	if !expired(session) {
		t.Errorf("unused session whose sandbox is lost = %+v, want it ended as expired, without a sandbox", i.sessionOf(session.ID))
	}
}

// A sandbox that crashed while no turn ran is reverted to its last snapshot,
// and the session's next turn wakes it.
func TestACrashedSandboxIsRevertedAndItsSessionGoesOn(t *testing.T) {
	i := install(t, func(config *Config) { config.Sweep = 20 * time.Millisecond })
	driver, _ := i.supervisor()
	session := i.session(store.Agent{})
	first := i.send(driver, session, "hello")
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("finished", finished)
	i.ended(first.ID)

	i.service.Crash(given.Sandbox, "out of memory")
	i.eventually("the crashed sandbox is reverted", func() bool { return i.service.State(given.Sandbox) == sandbox.Asleep })
	i.eventually("the session records that its sandbox is asleep", func() bool {
		return i.sessionOf(session.ID).SandboxState == store.SandboxAsleep
	})
	next := i.send(driver, session, "and then")
	if again := i.service.Turn(t); again.ID != next.ID.String() || again.Sandbox != given.Sandbox {
		t.Errorf("next turn = %+v", again)
	}
}

// A turn whose sandbox crashes fails, and the sandbox is reverted for the
// session's next turn.
func TestATurnWhoseSandboxCrashesFails(t *testing.T) {
	// No look at the sandboxes corrects the recorded state meanwhile.
	i := install(t, func(config *Config) { config.Sweep = time.Minute })
	driver, _ := i.supervisor()
	session := i.session(store.Agent{})
	turn := i.send(driver, session, "hello")
	given := i.service.Turn(t)
	given.Tell("started", started)
	i.eventually("the turn has started", func() bool { return i.turn(turn.ID).StartedAt != nil })

	i.service.Crash(given.Sandbox, "out of memory")
	ended := i.ended(turn.ID)
	if !failed(ended, store.FailureSandboxLost) || !strings.Contains(ended.Failure.Message, "out of memory") {
		t.Errorf("ended turn = %+v, failure = %+v", ended, ended.Failure)
	}
	if state, kept := i.service.State(given.Sandbox), i.sessionOf(session.ID).SandboxState; state != sandbox.Asleep || kept != store.SandboxAsleep {
		t.Errorf("the crashed sandbox is %s, recorded as %q; want it reverted and recorded asleep", state, kept)
	}
	next := i.send(driver, session, "and then")
	if again := i.service.Turn(t); again.ID != next.ID.String() || again.Sandbox != given.Sandbox {
		t.Errorf("next turn = %+v", again)
	}
}

// A sandbox whose worker goes away is put to sleep durably, so that its
// session goes on on another worker.
func TestASandboxWhoseWorkerGoesAwayIsPutToSleep(t *testing.T) {
	i := install(t)
	driver := New(i.config, i.service, i.store, i.events, metrics.New(nil, nil))
	session := i.session(store.Agent{})
	name := sandbox.Name(session.ID)
	if err := i.service.Create(ctx, sandbox.Request{Session: session.ID}); err != nil {
		t.Fatal(err)
	}
	if err := i.service.Resume(ctx, name); err != nil {
		t.Fatal(err)
	}
	i.service.Drain(name)
	driver.look(ctx)
	if i.service.State(name) != sandbox.Asleep || i.service.Durable(name) != 1 {
		t.Errorf("sandbox of a worker that goes away = %s, put to sleep durably %d times; want asleep, once", i.service.State(name), i.service.Durable(name))
	}
}

func TestAHarnessThatAnInstallationHas(t *testing.T) {
	i := install(t)
	driver := New(i.config, i.service, i.store, i.events, metrics.New(nil, nil))
	if !driver.HasHarness("opencode") || driver.HasHarness("codex") {
		t.Error("HasHarness does not match the configured harnesses")
	}
}

// MCP servers can share a host, and a path, with each other and with the
// provider. The gateway reads the requests to a server with a secret, and
// those to the provider's host, which name their server for the Supervisor to
// put its headers into. The gateway passes the TLS of other servers through.
func TestMcpServersAtTheSameHost(t *testing.T) {
	i := install(t)
	driver, _ := i.supervisor()
	project, err := i.store.CreateProject(ctx, store.Project{Slug: "project-" + uuid.NewString()})
	if err != nil {
		t.Fatal(err)
	}
	provider, err := i.store.CreateProvider(ctx, store.Provider{ID: uuid.New(), ProjectID: project.ID, Name: "gateway", URL: "https://gateway.example.com/v1", APIKey: []byte("sealed")})
	if err != nil {
		t.Fatal(err)
	}
	secret := func(name string) store.Header { return store.Header{Name: name, Sealed: []byte("sealed")} }
	plain := func(name string) store.Header { return store.Header{Name: name, Value: "a value"} }
	var servers []uuid.UUID
	for _, server := range []store.McpServer{
		{Slug: "token", URL: "https://gateway.example.com/mcp", Headers: []store.Header{secret("authorization")}},
		{Slug: "plain", URL: "https://gateway.example.com/mcp", Headers: []store.Header{plain("authorization")}},
		{Slug: "prod", URL: "https://tools.example.com/grafana", Headers: []store.Header{secret("authorization"), plain("x-base-url")}},
		{Slug: "dev", URL: "https://tools.example.com/grafana", Headers: []store.Header{secret("authorization"), plain("x-base-url")}},
		{Slug: "open", URL: "https://tools.example.com:8443/mcp", Headers: []store.Header{plain("authorization")}},
	} {
		server.ID, server.ProjectID, server.Transport = uuid.New(), project.ID, store.TransportHTTP
		made, err := i.store.CreateMcpServer(ctx, server)
		if err != nil {
			t.Fatal(err)
		}
		servers = append(servers, made.ID)
	}
	agent, err := i.store.CreateAgent(ctx, project.ID, store.Agent{
		Slug: "agent", Harness: "opencode", Model: store.Model{Provider: provider.ID, Name: "a-model"}, McpServers: servers,
	})
	if err != nil {
		t.Fatal(err)
	}
	session, err := i.store.CreateSession(ctx, agent.ID, uuid.Nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	i.send(driver, session, "hello")
	given := i.service.Turn(t)
	var named []string
	for _, server := range given.McpServers {
		marked := slices.Contains(server.Headers, runnertest.McpHeader{Name: credentials.ServerHeader, Value: server.ID})
		named = append(named, fmt.Sprintf("%s %t", server.Name, marked))
	}
	if want := []string{"token true", "plain true", "prod true", "dev true", "open false"}; !slices.Equal(named, want) {
		t.Errorf("MCP servers of the turn, and whether they name themselves = %v, want %v", named, want)
	}
	egress := i.service.Made()[given.Sandbox].Egress
	gateway, tools := sandbox.Host{TLS: true, Name: "gateway.example.com", Port: 443}, sandbox.Host{TLS: true, Name: "tools.example.com", Port: 443}
	if len(egress.Secrets) != 1 || !slices.Equal(egress.Read, []sandbox.Host{gateway, tools, tools}) ||
		!slices.Contains(egress.Hosts, sandbox.Host{TLS: true, Name: "tools.example.com", Port: 8443}) {
		t.Errorf("egress of the sandbox = %+v, want the provider's key, and the servers with secrets read", egress)
	}
}

// The runner of a turn is given the files elsewhere that the turn's message
// names, by their addresses and names.
func TestTheRunnerIsGivenTheFilesThatAMessageNames(t *testing.T) {
	i := install(t)
	driver, _ := i.supervisor()
	session := i.session(store.Agent{})
	links := []store.Link{
		{URL: "https://files.example.com/q3.pdf", Name: "Third quarter.pdf", MediaType: "application/pdf"},
		{URL: "https://files.example.com/a.txt"},
	}
	if _, err := driver.Accept(ctx, session.ID, uuid.Nil, store.Message{Text: "read these", Links: links}); err != nil {
		t.Fatal(err)
	}
	driver.Wake()
	want := []runnertest.Link{{URL: "https://files.example.com/q3.pdf", Name: "Third quarter.pdf"}, {URL: "https://files.example.com/a.txt"}}
	if given := i.service.Turn(t); !slices.Equal(given.Links, want) {
		t.Errorf("the runner was given the links %+v, want %+v", given.Links, want)
	}
	// A message that names none gives none.
	other := i.session(store.Agent{})
	i.send(driver, other, "hello")
	if given := i.service.Turn(t); given.Links != nil {
		t.Errorf("the runner of a message that names no files was given the links %+v", given.Links)
	}
}
