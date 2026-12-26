package driver

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	credprovider "go.ate.dev/substrate/api/credprovider/v1"

	"aviary/supervisor/internal/gateway"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

type sessionCommand struct {
	Writer               sandbox.SessionWriter
	After, Through, Work int64
	Attempt              int64
	Request              string
	Option               string `json:"option_id"`
}

// saved returns the session event as the store has it, or "" if it has none.
func (i *installation) saved(stream uuid.UUID, seq int64) string {
	i.t.Helper()
	conn, err := pgx.Connect(ctx, i.database)
	if err != nil {
		i.t.Fatal(err)
	}
	defer conn.Close(ctx)
	var body string
	err = conn.QueryRow(ctx, "select convert_from(body, 'UTF8') from session_events where stream_id = $1 and seq = $2", stream, seq).Scan(&body)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		i.t.Fatal(err)
	}
	return body
}

func TestSessionActivityHandoff(t *testing.T) {
	i := install(t)
	i.service.KeepProcesses()
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	calls := make(chan sessionCommand, 128)
	events := make(chan string, 10)
	i.service.SessionControl = func(w http.ResponseWriter, req *http.Request, op string, body json.RawMessage) {
		var c sessionCommand
		if err := json.Unmarshal(body, &c); err != nil {
			t.Error(err)
			return
		}
		if op == "confirm_session" {
			w.WriteHeader(204)
			return
		}
		select {
		case calls <- c:
		case <-req.Context().Done():
			return
		}
		switch op {
		case "session_events":
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			for {
				select {
				case event := <-events:
					if _, err := fmt.Fprint(w, event); err != nil {
						return
					}
					w.(http.Flusher).Flush()
				case <-req.Context().Done():
					return
				}
			}
		case "stop_work":
			// The first response is lost. Even a successful retry is not an idle event.
			if c.Writer.ControlSeq == 1 {
				w.WriteHeader(503)
				return
			}
			w.WriteHeader(204)
		default:
			w.WriteHeader(204)
		}
	}
	next := func(min int64, match func(sessionCommand) bool) sessionCommand {
		t.Helper()
		timeout := time.After(5 * time.Second)
		for {
			select {
			case c := <-calls:
				if c.Writer.ControlSeq >= min && match(c) {
					return c
				}
			case <-timeout:
				t.Fatal("session command not received")
			}
		}
	}
	d, stop := i.supervisor()
	session := i.session(store.Agent{})
	turn := i.send(d, session, "start A and B")
	given := i.service.Turn(t)
	if !given.SessionEvents {
		t.Fatal("Supervisor did not announce support for session events")
	}
	given.Tell("started", map[string]any{"harness_session_id": "s", "session_stream": pos})
	opening := next(1, func(c sessionCommand) bool { return c.After == 0 })
	if opening.Writer.SessionID != session.ID || opening.Writer.StreamID != pos.ID || opening.Writer.ControlSeq != 1 {
		t.Fatal(opening)
	}
	send := func(work int, name, data string) {
		pos.Through++
		events <- fmt.Sprintf("id: %d\nevent: %s\ndata: "+`{"harness_id":%q,"session_id":"s","work":{"start":%d,"turn_id":%q},"data":%s}`+"\n\n", pos.Through, name, pos.Harness, work, turn.ID, data)
	}
	send(1, "subagent.update", `{"sessionId":"A","capabilities":{"cancel":{}},"state":{"state":"running"}}`)
	send(2, "subagent.update", `{"sessionId":"B","state":{"state":"running"}}`)
	given.Tell("finished", map[string]any{"stop_reason": "end_turn", "session_stream": pos})
	if result := i.ended(turn.ID); result.State != store.TurnCompleted {
		t.Fatal(result)
	}
	if err := d.CancelWork(ctx, store.ActivityID{Session: session.ID, Stream: pos.ID, Seq: 1}, session.Owner, false); err != nil {
		t.Fatal(err)
	}
	next(1, func(c sessionCommand) bool { return c.Work == 1 })
	stop()
	i.service.Drain(given.Sandbox)
	d.evacuate(ctx)
	if i.sessionOf(session.ID).SandboxState != store.SandboxAsleep {
		t.Fatal("evacuation did not put the runner to sleep")
	}
	d, _ = i.supervisor()
	next(2, func(c sessionCommand) bool { return c.After == 2 })
	next(2, func(c sessionCommand) bool { return c.Work == 1 })
	second := i.send(d, session, "continue")
	foreground := i.service.Turn(t)
	foreground.Tell("started", map[string]any{"harness_session_id": "s", "session_stream": pos})
	send(1, "subagent.update", `{"sessionId":"A","state":{"state":"idle","stopReason":"cancelled"}}`)
	send(2, "approval.requested", `{"id":"4","options":[{"id":"once"}]}`)
	i.eventually("background approval committed", func() bool { r, err := i.store.Receiver(ctx, session.ID); return err == nil && r.Through == 4 })
	if err := d.AnswerActivity(ctx, store.ActivityID{Session: session.ID, Stream: pos.ID, Seq: 4}, session.Owner, "once"); err != nil {
		t.Fatal(err)
	}
	next(2, func(c sessionCommand) bool { return c.Request == "4" && c.Option == "once" })
	send(2, "approval.resolved", `{"id":"4","outcome":"selected","option_id":"once"}`)
	send(2, "message.delta", `{"text":"done"}`)
	send(2, "subagent.update", `{"sessionId":"B","state":{"state":"idle","stopReason":"end_turn"}}`)
	foreground.Tell("finished", map[string]any{"stop_reason": "end_turn", "session_stream": pos})
	if result := i.ended(second.ID); result.State != store.TurnCompleted {
		t.Fatal(result)
	}
	if i.service.Activations() != 2 {
		t.Fatal("reactivated a prompt on takeover")
	}
	if total, err := i.store.RootGeneration(ctx, turn.ID); err != nil || total.Events != 9 {
		t.Fatal(total, err)
	}
}

// An empty event closes the stream.
func (i *installation) holdSessionEvents() chan<- string {
	output := make(chan string, 1)
	i.service.SessionControl = func(w http.ResponseWriter, req *http.Request, op string, _ json.RawMessage) {
		if op != "session_events" {
			w.WriteHeader(204)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		for {
			select {
			case event := <-output:
				if event == "" {
					return
				}
				fmt.Fprint(w, event)
				w.(http.Flusher).Flush()
			case <-req.Context().Done():
				return
			}
		}
	}
	return output
}

func TestShortPromptDuringSessionFollowUp(t *testing.T) {
	i := install(t)
	output := i.holdSessionEvents()
	d, _ := i.supervisor()
	session := i.session(store.Agent{})
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	first := i.send(d, session, "start child")
	runner := i.service.Turn(t)
	runner.Tell("started", map[string]any{"harness_session_id": "s", "session_stream": pos})
	child := func(state string) {
		pos.Through++
		output <- fmt.Sprintf("id: %d\nevent: subagent.update\ndata: "+`{"harness_id":%q,"session_id":"s","work":{"start":1,"turn_id":%q},"data":{"sessionId":"child","state":{"state":%q}}}`+"\n\n", pos.Through, pos.Harness, first.ID, state)
	}
	child("running")
	runner.Tell("finished", map[string]any{"stop_reason": "end_turn", "session_stream": pos})
	if i.ended(first.ID).State != store.TurnCompleted {
		t.Fatal("parent failed")
	}
	child("idle")
	i.eventually("child idle", func() bool {
		r, err := i.store.Receiver(ctx, session.ID)
		return err == nil && !r.Busy && r.Through == 2
	})

	second := i.send(d, session, "quick question")
	runner = i.service.Turn(t)
	runner.Tell("started", map[string]any{"harness_session_id": "s", "session_stream": pos})
	runner.Tell("finished", map[string]any{"stop_reason": "end_turn", "session_stream": pos})
	if i.ended(second.ID).State != store.TurnCompleted {
		t.Fatal("second prompt failed")
	}
	if r, err := i.store.Receiver(ctx, session.ID); err != nil || r.Retirable {
		t.Error("receiver retired before the follow-up", r, err)
	}
	body := fmt.Sprintf(`{"harness_id":%q,"session_id":"s","data":{"text":"child finished"}}`, pos.Harness)
	output <- "id: 3\nevent: message.delta\ndata: " + body + "\n\n"
	i.eventually("parent follow-up persisted without another prompt", func() bool { return i.saved(pos.ID, 3) == body })
}

func TestSetupChangeDuringActivityHandoff(t *testing.T) {
	i := install(t)
	output := i.holdSessionEvents()
	d, stop := i.supervisor()
	session := i.session(store.Agent{})
	first := i.send(d, session, "start a child")
	runner := i.service.Turn(t)
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	runner.Tell("started", map[string]any{"harness_session_id": "s", "session_stream": pos})
	child := func(seq int, state string) {
		output <- fmt.Sprintf("id: %d\nevent: subagent.update\ndata: "+`{"harness_id":%q,"session_id":"s","work":{"start":1,"turn_id":%q},"data":{"sessionId":"child","state":%s}}`+"\n\n", seq, pos.Harness, first.ID, state)
	}
	child(1, `{"state":"running"}`)
	pos.Through = 1
	runner.Tell("finished", map[string]any{"stop_reason": "end_turn", "session_stream": pos})
	if i.ended(first.ID).State != store.TurnCompleted {
		t.Fatal("parent failed")
	}
	stop()

	agent, err := i.store.Agent(ctx, session.AgentID)
	if err != nil {
		t.Fatal(err)
	}
	agent.Instructions = "new instructions"
	if _, err := i.store.ReplaceAgent(ctx, agent); err != nil {
		t.Fatal(err)
	}
	d = i.driverWithLog(i.log)
	next := i.send(d, session, "continue")
	storetest.Dispatch(t, i.store)
	r := i.claim(d, next.ID)
	if attached, err := d.attempt(ctx, r); attached != nil || err == nil || r.givenUp != nil || i.service.Activations() != 1 {
		t.Fatal("attempted to replace an active harness", attached, err)
	}
	if err := i.log.Leave(ctx, next.ID, r.follower.id); err != nil {
		t.Fatal(err)
	}
	i.start(d)
	i.eventually("receiver adopted despite changed instructions", func() bool {
		got, err := i.store.Receiver(ctx, session.ID)
		return err == nil && got.Control >= 2 && got.Busy
	})
	pos.Through = 2
	child(2, `{"state":"idle","stopReason":"end_turn"}`)
	resumed := i.service.Turn(t)
	if resumed.Instructions != agent.Instructions {
		t.Fatal("new instructions not applied")
	}
	pos.Harness = uuid.New()
	resumed.Tell("started", map[string]any{"harness_session_id": "s", "session_stream": pos})
	resumed.Tell("finished", map[string]any{"stop_reason": "end_turn", "session_stream": pos})
	if i.ended(next.ID).State != store.TurnCompleted || i.service.Activations() != 2 {
		t.Fatal("next prompt failed")
	}
}

// sessionLog plays the session's stream of a runner, which tells whatever
// comes after the position that it is asked for, and only on this stream.
type sessionLog struct {
	mu     sync.Mutex
	pos    store.SessionPosition
	events []string
	told   chan struct{}
}

func newSessionLog() *sessionLog {
	return &sessionLog{pos: store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}, told: make(chan struct{})}
}

func (l *sessionLog) position() store.SessionPosition {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pos
}

// change has the runner do something at once, as far as anyone can tell.
func (l *sessionLog) change(do func(tell func(name, data string))) {
	l.mu.Lock()
	defer l.mu.Unlock()
	do(func(name, data string) {
		l.pos.Through++
		l.events = append(l.events, fmt.Sprintf("id: %d\nevent: %s\ndata: {\"harness_id\":%q,\"session_id\":\"s\",%s}\n\n", l.pos.Through, name, l.pos.Harness, data))
	})
	close(l.told)
	l.told = make(chan struct{})
}

// serve returns false if it refused the writer of another stream.
func (l *sessionLog) serve(w http.ResponseWriter, req *http.Request, op string, raw json.RawMessage) bool {
	var cmd sessionCommand
	_ = json.Unmarshal(raw, &cmd)
	if op != "session_events" {
		w.WriteHeader(http.StatusNoContent)
		return true
	}
	for open := false; ; open = true {
		l.mu.Lock()
		stream, events, told := l.pos.ID, l.events, l.told
		l.mu.Unlock()
		switch {
		case stream == cmd.Writer.StreamID:
		case open:
			return true
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"reason":"execution_mismatch"}`)
			return false
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for ; cmd.After < int64(len(events)); cmd.After++ {
			fmt.Fprint(w, events[cmd.After])
		}
		w.(http.Flusher).Flush()
		select {
		case <-told:
		case <-req.Context().Done():
			return true
		}
	}
}

// The next turn can begin on another harness while the last one's work is
// still followed. Its events can come before its start is saved, or after.
// Neither may fail the turn or hold up its end until the next scan.
func TestTurnOnAnotherHarnessThanTheOneFollowed(t *testing.T) {
	for _, tc := range []struct {
		name                string
		runner, start, late bool
	}{
		{"it tells of something first", false, false, false},
		{"its start is saved first", false, true, false},
		{"another runner is noticed first", true, false, false},
		{"the start on another runner is saved first", true, true, false},
		{"another runner takes long to start", true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			i := install(t, func(c *Config) {
				c.Sweep = 10 * time.Second
				if tc.late {
					c.CancelGrace = 300 * time.Millisecond
				}
			})
			log := newSessionLog()
			var refused atomic.Bool
			i.service.SessionControl = func(w http.ResponseWriter, req *http.Request, op string, raw json.RawMessage) {
				refused.Store(!log.serve(w, req, op, raw))
			}
			d, _ := i.supervisor()
			session := i.session(store.Agent{})
			first := i.send(d, session, "start a server")
			given := i.service.Turn(t)
			given.Tell("started", map[string]any{"harness_session_id": "s", "session_stream": log.position()})
			log.change(func(tell func(name, data string)) {
				tell("terminal.update", fmt.Sprintf(`"work":{"start":1,"turn_id":%q},"data":{"terminalId":"T"}`, first.ID))
			})
			given.Tell("finished", map[string]any{"stop_reason": "end_turn", "session_stream": log.position()})
			i.ended(first.ID)
			i.eventually("the server is followed", func() bool { r, err := i.store.Receiver(ctx, session.ID); return err == nil && r.Busy })

			next := i.send(d, session, "and then")
			given = i.service.Turn(t)
			begin := log.position()
			start := func() {
				given.Tell("started", map[string]any{"harness_session_id": "s", "session_stream": begin})
				i.eventually("the start is saved", func() bool { return i.turn(next.ID).StartedAt != nil })
			}
			title := func(tell func(name, data string)) { tell("session.update", `"data":{"title":"A server"}`) }
			begin.Harness = uuid.New()
			if tc.runner {
				begin.ID, begin.Through = uuid.New(), 0
			} else {
				begin.Through++ // The end of the last harness.
			}
			if tc.start && !tc.runner {
				start()
			}
			log.change(func(tell func(name, data string)) {
				if tc.runner {
					log.pos, log.events = begin, nil
					return
				}
				tell("harness.ended", `"reason":"disconnected"`)
				log.pos.Harness = begin.Harness
				title(tell)
			})
			if tc.start && tc.runner {
				start() // Before it refuses whoever still wants the last stream.
			}
			if !tc.start {
				i.eventually("the other harness is noticed", func() bool {
					r, err := i.store.Receiver(ctx, session.ID)
					return refused.Load() || !tc.runner && err == nil && r.RecoverBy != nil
				})
				time.Sleep(100 * time.Millisecond)
				if _, err := i.store.Receiver(ctx, session.ID); err != nil {
					t.Fatal("the last harness was given up before the next could start: ", err)
				}
				if tc.late {
					i.eventually("the last harness is given up", func() bool {
						_, err := i.store.Receiver(ctx, session.ID)
						return errors.Is(err, store.ErrNotFound)
					})
				}
				start()
			}
			log.change(title)
			begun := time.Now()
			i.eventually("the next harness is followed", func() bool {
				r, err := i.store.Receiver(ctx, session.ID)
				return err == nil && r.SessionPosition == log.position() && r.RecoverBy == nil
			})
			if took := time.Since(begun); took > 700*time.Millisecond {
				t.Errorf("it was followed after %v", took)
			}
			given.Tell("finished", map[string]any{"stop_reason": "end_turn", "session_stream": log.position()})
			if ended := i.ended(next.ID); ended.State != store.TurnCompleted {
				t.Fatalf("ended turn = %+v, failure = %+v", ended, ended.Failure)
			}
			if work, err := i.store.EndedWork(ctx, session.ID, uuid.Nil, 10); err != nil || len(work) != 1 || work[0].State != "unknown" {
				t.Fatalf("work = %+v, %v", work, err)
			}
		})
	}
}

func TestMissingSessionPrefix(t *testing.T) {
	i := install(t, func(c *Config) { c.CancelGrace = 300 * time.Millisecond })
	i.holdSessionEvents()
	d, _ := i.supervisor()
	session := i.session(store.Agent{})
	turn := i.send(d, session, "missing child update")
	given := i.service.Turn(t)
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	given.Tell("started", map[string]any{"harness_session_id": "s", "session_stream": pos})
	pos.Through = 1
	given.Tell("finished", map[string]any{"stop_reason": "end_turn", "session_stream": pos})
	if got := i.ended(turn.ID); got.State != store.TurnCompleted {
		t.Fatal(got)
	}
	if _, err := i.store.Receiver(ctx, session.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if i.service.Activations() != 1 {
		t.Fatal("reactivated after session loss")
	}
	// The process that could not be reconciled is replaced, and the one after
	// it is followed as usual.
	pos = store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	for _, fresh := range []bool{true, false} {
		later := i.send(d, session, "next")
		given := i.service.Turn(t)
		if given.Fresh != fresh {
			t.Fatal("fresh harness", given.Fresh)
		}
		given.Tell("started", map[string]any{"harness_session_id": "s", "session_stream": pos})
		given.Tell("finished", map[string]any{"stop_reason": "end_turn", "session_stream": pos})
		if got := i.ended(later.ID); got.State != store.TurnCompleted {
			t.Fatal(got)
		}
	}
}

// The snapshot that a crashed sandbox goes back to has a stream that ends
// before what the Supervisor saved of it.
func TestWorkEndsWithTheCrashOfItsSandbox(t *testing.T) {
	// The next look at all sandboxes is half a minute away.
	i := install(t, func(c *Config) { c.Sweep = 5 * time.Second })
	output := i.holdSessionEvents()
	d, _ := i.supervisor()
	session := i.session(store.Agent{})
	turn := i.send(d, session, "start a server")
	given := i.service.Turn(t)
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	given.Tell("started", map[string]any{"harness_session_id": "s", "session_stream": pos})
	output <- fmt.Sprintf("id: 1\nevent: terminal.update\ndata: {\"harness_id\":%q,\"session_id\":\"s\",\"work\":{\"start\":1,\"turn_id\":%q},\"data\":{\"terminalId\":\"T\",\"command\":\"serve\"}}\n\n", pos.Harness, turn.ID)
	pos.Through = 1
	given.Tell("finished", map[string]any{"stop_reason": "end_turn", "session_stream": pos})
	i.ended(turn.ID)

	i.service.Crash(given.Sandbox, atMemoryLimit)
	output <- ""
	i.eventually("the work is given up at once", func() bool {
		_, err := i.store.Receiver(ctx, session.ID)
		return errors.Is(err, store.ErrNotFound)
	})
	// No turn ran that could tell why.
	if work, err := i.store.EndedWork(ctx, session.ID, uuid.Nil, 10); err != nil || len(work) != 1 || work[0].State != "unknown" || work[0].StopReason != store.FailureOutOfMemory {
		t.Fatalf("work = %+v, %v", work, err)
	}
	i.eventually("the sandbox is reverted", func() bool { return i.service.State(given.Sandbox) == sandbox.Asleep })
	next := i.send(d, session, "and then")
	given = i.service.Turn(t)
	if given.ID != next.ID.String() || !given.Fresh {
		t.Fatalf("next turn = %+v", given)
	}
}

func TestSessionPrefixAfterItsTurnIsGivenUp(t *testing.T) {
	t.Run("delayed", func(t *testing.T) { givenUpParent(t, true) })
	t.Run("missing", func(t *testing.T) { givenUpParent(t, false) })
}

func givenUpParent(t *testing.T, delayed bool) {
	t.Parallel()
	i := install(t, func(c *Config) { c.CancelGrace = 1500 * time.Millisecond })
	i.service.Room(2)
	output := i.holdSessionEvents()
	d, stop := i.supervisor()
	session := i.session(store.Agent{})
	session.Owner = store.Person{Issuer: "local", Subject: "alice"}
	turn := i.send(d, session, "start a child")
	given := i.service.Turn(t)
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	given.Tell("started", map[string]any{"harness_session_id": "s", "session_stream": pos})
	i.cancel(turn.ID, true)
	given.Stopped(t)
	// It stops in time, but with a session event that has not come. The
	// time to wait for that ends after the time to stop.
	time.Sleep(500 * time.Millisecond)
	pos.Through = 1
	given.Tell("finished", map[string]any{"stop_reason": "cancelled", "session_stream": pos})
	var deadline time.Time
	i.eventually("session prefix requested", func() bool {
		r, err := i.store.Receiver(ctx, session.ID)
		if err != nil || !r.CatchingUp || r.RecoverBy == nil {
			return false
		}
		deadline = *r.RecoverBy
		return true
	})
	if end := i.ended(turn.ID); end.State != store.TurnCancelled || !end.OutcomeUnknown || time.Now().After(deadline) {
		t.Fatal("parent must be given up before session recovery", end.State, end.Failure, deadline)
	}
	stop()
	r, err := i.store.Receiver(ctx, session.ID)
	if err != nil || r.Retirable || !r.CatchingUp || r.RecoverBy == nil || !r.RecoverBy.Equal(deadline) {
		t.Fatalf("lost pending prefix after its parent was given up: %+v %v", r, err)
	}
	// Force a placement attempt between that and the first child event.
	d = i.driverWithLog(i.log)
	other := &store.Session{AgentID: session.AgentID, Owner: session.Owner}
	next := i.send(d, other, "same sender, another session")
	d.dispatch(t.Context())
	if got := i.turn(next.ID); got.State != store.TurnQueued || i.sandbox(other) != "" {
		t.Fatal("second session dispatched before recovery", got.State)
	}
	i.start(d)
	if delayed {
		child := func(seq int, state string) {
			output <- fmt.Sprintf("id: %d\nevent: subagent.update\ndata: "+`{"harness_id":%q,"session_id":"s","work":{"start":1,"turn_id":%q},"data":{"sessionId":"child","state":%s}}`+"\n\n", seq, pos.Harness, turn.ID, state)
		}
		child(1, `{"state":"running"}`)
		i.eventually("delayed child recovered", func() bool {
			got, err := i.store.Receiver(ctx, session.ID)
			if errors.Is(err, store.ErrNotFound) {
				t.Fatal("receiver retired without the child")
			}
			return err == nil && got.Through == 1 && got.Busy && !got.CatchingUp && got.RecoverBy == nil
		})
		if parent, err := i.store.SandboxCaller(ctx, session.ID); err != nil || parent.Parent != turn.ID {
			t.Fatal(parent, err)
		}
		if got := i.turn(next.ID); got.State != store.TurnQueued || i.service.Activations() != 1 {
			t.Fatal("second session started alongside the recovered child", got.State)
		}
		pos.Through = 2
		child(2, `{"state":"idle","stopReason":"end_turn"}`)
	}
	i.eventually("session receiver settled", func() bool {
		got, err := i.store.Receiver(ctx, session.ID)
		if errors.Is(err, store.ErrNotFound) {
			return true
		}
		if err != nil {
			t.Fatal(err)
		}
		if !delayed && (got.RecoverBy == nil || !got.RecoverBy.Equal(deadline)) {
			t.Fatal("changed recovery deadline", got)
		}
		return false
	})
	if !delayed && time.Now().Before(deadline) {
		t.Fatal("receiver retired before recovery deadline")
	}
	// Trigger the next placement pass without waiting for the periodic retry.
	d.Wake()
	b := i.service.Turn(t)
	if b.ID != next.ID.String() {
		t.Fatal("unexpected activation", b.ID)
	}
	stream := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	b.Tell("started", map[string]any{"harness_session_id": "other", "session_stream": stream})
	b.Tell("finished", map[string]any{"stop_reason": "end_turn", "session_stream": stream})
	if got := i.ended(next.ID); got.State != store.TurnCompleted {
		t.Fatal("worker place not released", got.State)
	}
	if i.service.Activations() != 2 {
		t.Fatal("unexpected activation")
	}
	if !delayed {
		later := i.send(d, session, "next")
		if got := i.service.Turn(t); got.ID != later.ID.String() || !got.Fresh {
			t.Fatal("missing prefix did not fence the harness", got.ID, got.Fresh)
		}
	}
}

func TestSessionReceiverDuringSleep(t *testing.T) {
	t.Run("approval after suspend reply", func(t *testing.T) { sleepingReceiver(t, false) })
	t.Run("surface before suspend reply", func(t *testing.T) { sleepingReceiver(t, true) })
}

func sleepingReceiver(t *testing.T, surface bool) {
	t.Parallel()
	i := install(t, func(c *Config) {
		c.SurfaceAwake = time.Millisecond
	})
	i.service.KeepProcesses()
	var subscriptions atomic.Int32
	cut := make(chan struct{}, 1)
	i.service.SessionControl = func(w http.ResponseWriter, req *http.Request, op string, _ json.RawMessage) {
		if op != "session_events" {
			w.WriteHeader(204)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		subscriptions.Add(1)
		select {
		case <-cut:
		case <-req.Context().Done():
		}
	}
	d := i.driverWithLog(i.log)
	sleep := blockedSleep{i.service, make(chan string), make(chan struct{})}
	if surface {
		d.sandboxes = sleep
	}
	stop := i.start(d)
	session := i.session(store.Agent{})
	turn := i.send(d, session, "wait for user input")
	given := i.service.Turn(t)
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	given.Tell("started", map[string]any{"harness_session_id": "s", "session_stream": pos})
	i.eventually("session subscription", func() bool { return subscriptions.Load() == 1 })
	if surface {
		given.Tell("surface.update", map[string]any{"id": "form", "message": map[string]string{"name": "mail"}})
		given.Tell("surface.waiting", map[string]string{"id": "form", "request": "1"})
		sleep.expect(t, given.Sandbox)
	} else {
		given.Tell("approval.requested", asks)
		i.eventually("approval", func() bool { return i.turn(turn.ID).WaitingSince != nil })
		actor := i.sessionOf(session.ID)
		if err := d.suspend(ctx, session.ID, actor.Sandbox, actor.SandboxUID); err != nil {
			t.Fatal(err)
		}
	}
	cut <- struct{}{}
	i.left(d, session.ID)
	close(sleep.reply)
	i.eventually("sleep recorded", func() bool { return i.sessionOf(session.ID).SandboxState == store.SandboxAsleep })
	stop()
	// Simulate a wait longer than the recovery window, followed by takeover.
	storetest.Exec(t, i.database, "update session_receivers set recover_by = now()-interval '1 minute' where recover_by is not null")
	i.supervisor()
	if surface {
		i.answer(turn.ID, "1", json.RawMessage(`{"text":"yes"}`))
		if id, body := given.Replied(t); id != "1" || string(body) != `{"text":"yes"}` {
			t.Fatal(id, string(body))
		}
		given.Tell("surface.answered", map[string]string{"id": "form", "request": "1", "text": "yes"})
	} else {
		i.answer(turn.ID, "1", nil)
		if request, option := given.Answered(t); request != "1" || option != "once" {
			t.Fatal(request, option)
		}
		given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
	}
	i.eventually("session subscription resumes", func() bool {
		r, err := i.store.Receiver(ctx, session.ID)
		if errors.Is(err, store.ErrNotFound) {
			t.Fatal("session lost after normal sleep")
		}
		return err == nil && r.ID == pos.ID && r.RecoverBy == nil && subscriptions.Load() == 2
	})
	given.Tell("finished", map[string]any{"stop_reason": "end_turn", "session_stream": pos})
	if end := i.ended(turn.ID); end.State != store.TurnCompleted || i.service.Activations() != 1 {
		t.Fatal(end)
	}
}

func TestDispatchReusesBackgroundPlace(t *testing.T) {
	t.Parallel()
	i := install(t)
	i.service.Room(2)
	output := i.holdSessionEvents()
	d, stop := i.supervisor()
	a := i.session(store.Agent{})
	a.Owner = store.Person{Issuer: "local", Subject: "alice"}
	b := &store.Session{AgentID: a.AgentID, Owner: a.Owner}

	warm := i.send(d, b, "warm up")
	runner := i.service.Turn(t)
	idle := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	runner.Tell("started", map[string]any{"harness_session_id": "b", "session_stream": idle})
	runner.Tell("finished", map[string]any{"stop_reason": "end_turn", "session_stream": idle})
	if i.ended(warm.ID).State != store.TurnCompleted {
		t.Fatal("warmup failed")
	}
	i.eventually("B released its place", func() bool {
		_, err := i.store.Receiver(ctx, b.ID)
		return errors.Is(err, store.ErrNotFound)
	})

	first := i.send(d, a, "start a child")
	runner = i.service.Turn(t)
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	runner.Tell("started", map[string]any{"harness_session_id": "a", "session_stream": pos})
	output <- fmt.Sprintf("id: 1\nevent: subagent.update\ndata: "+`{"harness_id":%q,"session_id":"a","work":{"start":1,"turn_id":%q},"data":{"sessionId":"child","state":{"state":"running"}}}`+"\n\n", pos.Harness, first.ID)
	pos.Through = 1
	runner.Tell("finished", map[string]any{"stop_reason": "end_turn", "session_stream": pos})
	if i.ended(first.ID).State != store.TurnCompleted {
		t.Fatal("parent failed")
	}
	stop()
	if i.sessionOf(a.ID).SandboxState != store.SandboxAwake || i.sessionOf(b.ID).SandboxState != store.SandboxAwake {
		t.Fatal("expected both sandboxes to be awake")
	}
	d = i.driverWithLog(i.log)
	blocked := i.send(d, b, "needs a place")
	reuse := i.send(d, a, "continue alongside the child")
	behind := i.send(d, a, "later")
	for _, id := range []uuid.UUID{b.ID, a.ID} {
		holders, err := i.store.PlaceHolders(ctx, a.Owner)
		if err != nil || len(holders) != 1 || (holders[0].ID == id) != (id == a.ID) {
			t.Fatal(id, holders, err)
		}
	}
	i.start(d)
	for _, want := range []store.Turn{reuse, behind} {
		foreground := i.service.Turn(t)
		if foreground.ID != want.ID.String() || i.turn(blocked.ID).State != store.TurnQueued {
			t.Fatal("wrong dispatch order", foreground.ID)
		}
		if want.ID == reuse.ID && i.turn(behind.ID).State != store.TurnQueued {
			t.Fatal("overlapping prompts in the same session")
		}
		foreground.Tell("started", map[string]any{"harness_session_id": "a", "session_stream": pos})
		foreground.Tell("finished", map[string]any{"stop_reason": "end_turn", "session_stream": pos})
		if i.ended(want.ID).State != store.TurnCompleted {
			t.Fatal("follow-up failed")
		}
	}
}

func TestTerminalStopAndParentFollowUp(t *testing.T) {
	i := install(t)
	events := i.holdSessionEvents()
	serve := i.service.SessionControl
	var stops atomic.Int32
	var attempts sync.Map
	i.service.SessionControl = func(w http.ResponseWriter, req *http.Request, op string, body json.RawMessage) {
		if op == "stop_work" {
			var c sessionCommand
			if err := json.Unmarshal(body, &c); err != nil || c.Work != 1 {
				t.Error(c, err)
			}
			stops.Add(1)
			attempts.Store(c.Attempt, true)
		}
		serve(w, req, op, body)
	}
	asked := func() (count int) {
		attempts.Range(func(any, any) bool { count++; return true })
		return count
	}
	d, stop := i.supervisor()
	session := i.session(store.Agent{})
	first := i.send(d, session, "start job")
	runner := i.service.Turn(t)
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	runner.Tell("started", map[string]any{"harness_session_id": "s", "session_stream": pos})
	send := func(work int, name, data string) {
		pos.Through++
		events <- fmt.Sprintf("id: %d\nevent: %s\ndata: "+`{"harness_id":%q,"session_id":"s","work":{"start":%d},"data":%s}`+"\n\n", pos.Through, name, pos.Harness, work, data)
	}
	send(1, "terminal.update", `{"terminalId":"job","capabilities":{"cancel":{}}}`)
	runner.Tell("finished", map[string]any{"stop_reason": "end_turn", "session_stream": pos})
	if i.ended(first.ID).State != store.TurnCompleted {
		t.Fatal("parent failed")
	}
	id := store.ActivityID{Session: session.ID, Stream: pos.ID, Seq: 1}
	if err := d.CancelWork(ctx, id, session.Owner, false); err != nil {
		t.Fatal(err)
	}
	// The Runner acknowledges delivery before the adapter can refuse it.
	i.eventually("redelivered before exit", func() bool { return stops.Load() >= 2 })
	if asked() != 1 {
		t.Fatal("a repeated command looks like another request")
	}
	storetest.Exec(t, i.database, "update session_work set confirm_by = now()")
	if err := d.CancelWork(ctx, id, session.Owner, false); err != nil {
		t.Fatal(err)
	}
	i.eventually("asked again", func() bool { return asked() == 2 })
	send(1, "terminal.update", `{"terminalId":"job","exitStatus":{}}`)
	send(3, "parent.running", "{}")
	i.eventually("parent running", func() bool {
		r, err := i.store.Receiver(ctx, session.ID)
		return err == nil && r.Through == 3 && r.Busy
	})
	stop()
	storetest.Exec(t, i.database, "update session_receivers set tail_until=now()-interval '1 minute'")
	i.supervisor()
	i.eventually("quiet parent adopted", func() bool {
		r, err := i.store.Receiver(ctx, session.ID)
		return err == nil && r.Control > 1 && !r.Retirable
	})
	send(3, "message.delta", `{"text":"late"}`)
	send(3, "parent.idle", "{}")
	i.eventually("parent settled", func() bool {
		r, err := i.store.Receiver(ctx, session.ID)
		return err == nil && r.Through == 5 && !r.Busy
	})
	if data := i.saved(pos.ID, 4); !strings.Contains(data, "late") {
		t.Fatal(data)
	}
}

func TestModelResponseAfterTerminal(t *testing.T) {
	t.Run("evacuation", func(t *testing.T) { delayedParent(t, false) })
	t.Run("other child", func(t *testing.T) { delayedParent(t, true) })
}

// Delay the harness's first parent.running until after a worker handoff
// or the last child exits. No new prompt should be needed to read it.
func delayedParent(t *testing.T, child bool) {
	i := install(t)
	i.service.KeepProcesses()
	events := i.holdSessionEvents()
	provider, err := i.store.CreateProvider(ctx, store.Provider{
		Name: "models", URL: "https://models.example.com/v1", APIKey: store.Credential{Plain: "sk-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	agent, err := i.store.CreateAgent(ctx, store.Agent{Name: "agent", Harness: "opencode", Provider: provider.ID, Model: "model"})
	if err != nil {
		t.Fatal(err)
	}
	session := &store.Session{AgentID: agent.ID}
	d, stop := i.supervisor()
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	send := func(work int64, turn uuid.UUID, name, data string) {
		pos.Through++
		events <- fmt.Sprintf("id: %d\nevent: %s\ndata: "+`{"harness_id":%q,"session_id":"s","work":{"start":%d,"turn_id":%q},"data":%s}`+"\n\n", pos.Through, name, pos.Harness, work, turn, data)
	}
	start := func(name, data string) store.Turn {
		t.Helper()
		turn := i.send(d, session, name)
		runner := i.service.Turn(t)
		runner.Tell("started", map[string]any{"harness_session_id": "s", "session_stream": pos})
		send(pos.Through+1, turn.ID, name, data)
		runner.Tell("finished", map[string]any{"stop_reason": "end_turn", "session_stream": pos})
		if i.ended(turn.ID).State != store.TurnCompleted {
			t.Fatal("prompt failed")
		}
		return turn
	}
	saved := func() {
		t.Helper()
		i.eventually("session events committed", func() bool {
			r, err := i.store.Receiver(ctx, session.ID)
			return err == nil && r.Through == pos.Through
		})
	}
	var first store.Turn
	if child {
		first = start("subagent.update", `{"sessionId":"A","state":{"state":"running"}}`)
		if caller, err := i.store.SandboxCaller(ctx, session.ID); err != nil || caller.Parent != first.ID {
			t.Fatal("single child", caller, err)
		}
	}
	job := start("terminal.update", `{"terminalId":"B"}`)
	send(pos.Through, job.ID, "terminal.update", `{"terminalId":"B","exitStatus":{}}`)
	saved()
	if caller, err := i.store.SandboxCaller(ctx, session.ID); err != nil || caller.Parent != uuid.Nil {
		t.Error("attributed possible parent response to child", caller, err)
	}
	if child {
		in := store.Submission{AgentID: agent.ID, Delegation: first.Delegate()}
		if _, _, _, err := i.store.Submit(ctx, uuid.New(), in, store.Limits{}); !errors.Is(err, store.ErrDelegation) {
			t.Fatalf("accepted a new delegation for A after B exited: %v", err)
		}
	}
	service := gateway.New(i.store, "aviary", "", gateway.Sources{})
	key := gateway.ProviderKey(provider.ID, sandbox.Host{TLS: true, Name: "models.example.com", Port: 443})
	answer, err := service.FetchSecret(ctx, &credprovider.FetchSecretRequest{Uri: key, ActorSpiffeId: "spiffe://substrate-actor.local/actor/aviary/" + i.sandbox(session)})
	if err != nil || string(answer.GetOpaqueBytes()) != "sk-1" {
		t.Fatal("model request", err)
	}
	if child {
		send(1, first.ID, "subagent.update", `{"sessionId":"A","state":{"state":"idle"}}`)
		saved()
	}
	stop()
	storetest.Exec(t, i.database, "update session_receivers set tail_until=now()")
	before, err := i.store.Receiver(ctx, session.ID)
	if err != nil || before.Busy || before.CatchingUp || !before.AwaitingModel {
		t.Fatal(before, err)
	}
	if !child {
		i.service.Drain(i.sandbox(session))
		d.evacuate(ctx)
		if i.sessionOf(session.ID).SandboxState != store.SandboxAsleep {
			t.Fatal("evacuation did not suspend")
		}
		// The other Supervisor may have stopped before it saw the sleep.
		storetest.Exec(t, i.database, "update session_receivers set recover_by=now()-interval '1 minute'")
	}
	i.supervisor()
	i.eventually("resumed for the model response", func() bool {
		r, err := i.store.Receiver(ctx, session.ID)
		if errors.Is(err, store.ErrNotFound) {
			t.Fatal("receiver retired before the response")
		}
		return err == nil && r.Control > before.Control && i.sessionOf(session.ID).SandboxState == store.SandboxAwake
	})
	work := pos.Through + 1
	send(work, uuid.Nil, "parent.running", "{}")
	send(work, uuid.Nil, "message.delta", `{"text":"late reply"}`)
	send(work, uuid.Nil, "parent.idle", "{}")
	saved()
	if data := i.saved(pos.ID, work+1); !strings.Contains(data, "late reply") {
		t.Fatal(data)
	}
	if r, err := i.store.Receiver(ctx, session.ID); err != nil || r.Busy || r.AwaitingModel {
		t.Fatal("parent did not settle", r, err)
	}
}

// background is a session whose Runner the test plays.
type background struct {
	*installation
	session *store.Session
	pos     store.SessionPosition
	events  chan<- string
}

func (i *installation) background() *background {
	i.t.Helper()
	i.service.KeepProcesses()
	return &background{i, i.session(store.Agent{}), store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}, i.holdSessionEvents()}
}

func (b *background) emit(work int64, name, data string) {
	b.pos.Through++
	b.events <- fmt.Sprintf("id: %d\nevent: %s\ndata: "+`{"harness_id":%q,"session_id":"s","work":{"start":%d},"data":%s}`+"\n\n", b.pos.Through, name, b.pos.Harness, work, data)
}

func (b *background) prompt(d *Driver, during func()) {
	b.t.Helper()
	turn := b.send(d, b.session, "prompt")
	runner := b.service.Turn(b.t)
	runner.Tell("started", map[string]any{"harness_session_id": "s", "session_stream": b.pos})
	during()
	runner.Tell("finished", map[string]any{"stop_reason": "end_turn", "session_stream": b.pos})
	if end := b.ended(turn.ID); end.State != store.TurnCompleted {
		b.t.Fatal(end.State, end.Failure)
	}
}

func (b *background) receiver() store.Receiver {
	b.t.Helper()
	r, err := b.store.Receiver(ctx, b.session.ID)
	if err != nil {
		b.t.Fatal("session events are no longer received: ", err)
	}
	return r
}

func (b *background) settled() {
	b.t.Helper()
	b.eventually("the receiver settles", func() bool {
		_, err := b.store.Receiver(ctx, b.session.ID)
		return errors.Is(err, store.ErrNotFound)
	})
}

// Whether the stream closes before or after the sleep is recorded, a model
// wait outlives the recovery window and ends at its own deadline.
func TestEvacuationWithoutWorkers(t *testing.T) {
	t.Run("stream closes first", func(t *testing.T) { evacuatedWait(t, true, true) })
	t.Run("sleep recorded first", func(t *testing.T) { evacuatedWait(t, false, true) })
	t.Run("no worker in time", func(t *testing.T) { evacuatedWait(t, true, false) })
}

func evacuatedWait(t *testing.T, cutFirst, inTime bool) {
	t.Parallel()
	b := install(t).background()
	d := b.driverWithLog(b.log)
	sleep := blockedSleep{b.service, make(chan string, 1), make(chan struct{})}
	d.sandboxes = sleep
	b.start(d)
	b.prompt(d, func() { b.emit(1, "terminal.update", `{"terminalId":"job"}`) })
	b.emit(1, "terminal.update", `{"terminalId":"job","exitStatus":{}}`)
	b.eventually("the exit is saved", func() bool { return !b.receiver().Busy })
	if err := b.store.AwaitModel(ctx, b.session.ID); err != nil || !b.receiver().AwaitingModel {
		t.Fatal(b.receiver(), err)
	}

	// Another sandbox takes the last place.
	other := uuid.New()
	if _, err := b.service.Create(ctx, sandbox.Request{Session: other}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.service.Resume(ctx, sandbox.Name(other)); err != nil {
		t.Fatal(err)
	}
	b.service.Room(1)
	b.service.Drain(b.sandbox(b.session))
	sleep.expect(t, b.sandbox(b.session))
	if cutFirst {
		b.events <- ""
		b.eventually("the interruption is recorded", func() bool { return b.receiver().RecoverBy != nil })
	}
	close(sleep.reply)
	b.eventually("the sleep is recorded", func() bool { return b.sessionOf(b.session.ID).SandboxState == store.SandboxAsleep })
	if cutFirst {
		storetest.Exec(t, b.database, "update session_receivers set recover_by=now()-interval '1 minute' where recover_by is not null")
	} else {
		b.events <- ""
	}
	control := b.receiver().Control
	b.eventually("the receiver retries", func() bool { return b.receiver().Control >= control+2 })

	if inTime {
		b.service.Room(2)
		b.eventually("the sandbox wakes", func() bool { return b.sessionOf(b.session.ID).SandboxState == store.SandboxAwake })
		work := b.pos.Through + 1
		b.emit(work, "parent.running", "{}")
		b.emit(work, "message.delta", `{"text":"late reply"}`)
		b.emit(work, "parent.idle", "{}")
		b.eventually("the follow-up is saved", func() bool { r := b.receiver(); return r.Through == b.pos.Through && !r.Busy })
	} else {
		storetest.Exec(t, b.database, "update session_receivers set model_until=now(), tail_until=now()")
		b.settled()
		b.service.Room(2)
	}
	b.prompt(d, func() {})
}

// Background work wakes the sandbox without anyone asking. What its snapshot
// kept of a turn that was stopped meanwhile must not go on with it.
func TestBackgroundWorkAfterAStoppedTurn(t *testing.T) {
	b := install(t, func(c *Config) { c.CancelGrace = time.Minute }).background()
	d, _ := b.supervisor()
	b.prompt(d, func() { b.emit(1, "terminal.update", `{"terminalId":"job"}`) })
	turn := b.send(d, b.session, "ask")
	given := b.service.Turn(t)
	given.Tell("started", map[string]any{"harness_session_id": "s", "session_stream": b.pos})
	given.Tell("approval.requested", asks)
	b.eventually("the turn waits", func() bool { return b.turn(turn.ID).WaitingSince != nil })
	other := uuid.New()
	if _, err := b.service.Create(ctx, sandbox.Request{Session: other}); err != nil {
		t.Fatal(err)
	}
	if _, err := b.service.Resume(ctx, sandbox.Name(other)); err != nil {
		t.Fatal(err)
	}
	b.service.Room(1)
	b.service.Drain(given.Sandbox)
	b.eventually("the sandbox sleeps", func() bool { return b.sessionOf(b.session.ID).SandboxState == store.SandboxAsleep })
	b.events <- ""
	b.cancel(turn.ID, true)
	if got := b.ended(turn.ID); got.State != store.TurnCancelled || got.OutcomeUnknown {
		t.Fatalf("stopped turn = %+v", got)
	}
	b.service.Room(2)
	given.Stopped(t)
	if r := b.receiver(); !r.Busy {
		t.Fatalf("the background work was given up: %+v", r)
	}
}

func TestTakeoverAfterRecoveryDeadline(t *testing.T) {
	b := install(t).background()
	d, stop := b.supervisor()
	b.prompt(d, func() { b.emit(1, "terminal.update", `{"terminalId":"job"}`) })
	stop()
	name := b.sandbox(b.session)
	b.service.Drain(name)
	d.evacuate(ctx)
	storetest.Exec(t, b.database, "update session_receivers set recover_by=now()-interval '1 minute'")
	d, _ = b.supervisor()
	b.settled()
	if b.service.Woken(name) != 1 {
		t.Fatal("resumed the job after its deadline")
	}
	next := b.send(d, b.session, "next")
	if got := b.service.Turn(t); got.ID != next.ID.String() || !got.Fresh {
		t.Fatal("the job would go on beside the turn", got.ID, got.Fresh)
	}
}
