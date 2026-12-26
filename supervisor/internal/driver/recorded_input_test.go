package driver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
	"aviary/supervisor/internal/turnrecord"
)

func acceptOption(t *testing.T, i *installation, r *run, request string) {
	t.Helper()
	message, _ := json.Marshal(map[string]string{"messageId": "answer-" + request})
	answer := turnrecord.Answer{OptionID: "once", Message: message}
	if got, _, err := i.store.AnswerTurnRequest(ctx, r.turn.ID, request, answer); err != nil || got != request {
		t.Fatalf("answer %s = %s, %v", request, got, err)
	}
}

// answeredAt returns when the person answered the request.
func (i *installation) answeredAt(turn uuid.UUID, request string) time.Time {
	i.t.Helper()
	conn, err := pgx.Connect(ctx, i.database)
	if err != nil {
		i.t.Fatal(err)
	}
	defer conn.Close(ctx)
	var at time.Time
	if err := conn.QueryRow(ctx, "select answered_at from turn_requests where turn_id = $1 and request_id = $2", turn, request).Scan(&at); err != nil {
		i.t.Fatal(err)
	}
	return at
}

// checkConfirmBy checks that the runner has the time of a recovery to confirm
// what was answered at a time, and no other limit.
func checkConfirmBy(t *testing.T, d *Driver, r *run, answered time.Time) {
	t.Helper()
	at, why := r.limit(d.config)
	if !at.Equal(answered.Add(d.config.Recovery)) || why.Reason != store.FailureRunner || r.turn.Clock.Deadline != nil {
		t.Fatalf("limit %v, %+v, deadline %v, want %v after %v", at, why, r.turn.Clock.Deadline, d.config.Recovery, answered)
	}
}

func readAnswers(t *testing.T, d *Driver, r *run, c *connection) {
	t.Helper()
	c.input = false
	if err := d.handleInput(ctx, r, c); err != nil {
		t.Fatal(err)
	}
}

func checkQuietWait(t *testing.T, d *Driver, r *run, c *connection) {
	t.Helper()
	r.follower.answers = make(chan struct{}, 1)
	d.following[r.turn.ID] = r.follower
	before := r.turn.Checkpoint
	for range 3 {
		d.sweep(ctx)
		step, _ := c.plan(r, d.config, time.Now())
		if len(r.follower.answers) != 0 || step != waitForInput || r.turn.Checkpoint != before {
			t.Fatalf("unanswered request triggered work: step %v, signals %d", step, len(r.follower.answers))
		}
	}
}

func TestOutputLimitBeforeCancellation(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	given := i.service.Turn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	given.Tell("started", started)
	readRecording(t, c, r)
	given.Tell("failed", store.Failure{Reason: store.FailureOutputLimit, Message: "limit"})
	i.cancel(r.turn.ID, false)
	if status, err := runner.Stop(ctx, r.execution(), time.Minute); err != nil || status.State != sandbox.Finished {
		t.Fatal(status, err)
	}
	ended := readRecording(t, c, r).ended
	if ended == nil || !failed(*ended, store.FailureOutputLimit) || ended.OutcomeUnknown || ended.RecordIncomplete {
		t.Fatalf("confirmed output limit lost to cancellation: %+v", ended)
	}
}

func TestOutputLimitWhileAnswering(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	given := i.service.Turn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	given.Tell("started", started)
	given.Tell("approval.requested", asks)
	for range 2 {
		readRecording(t, c, r)
	}
	acceptOption(t, i, r, "1")
	// The Runner has stopped taking answers but has not yet published its cancellations.
	if status, err := runner.Stop(ctx, r.execution(), time.Minute); err != nil || status.State != sandbox.Stopping {
		t.Fatal(status, err)
	}
	readAnswers(t, d, r, c)
	if given.AnswerCount() != 0 {
		t.Fatal("delivered an answer while stopping")
	}
	given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "cancelled"})
	given.Tell("failed", store.Failure{Reason: store.FailureOutputLimit, Message: "limit"})
	readRecording(t, c, r)
	ended := readRecording(t, c, r).ended
	if ended == nil || !failed(*ended, store.FailureOutputLimit) || ended.RecordIncomplete || ended.OutcomeUnknown {
		t.Fatal(ended)
	}
}

func TestOutputLimitBeforeSurfaceSleep(t *testing.T) {
	t.Run("awake", func(t *testing.T) { stoppingSurface(t, false) })
	t.Run("evacuated", func(t *testing.T) { stoppingSurface(t, true) })
}

func stoppingSurface(t *testing.T, evacuate bool) {
	i, d, r, runner := recordingTurn(t)
	i.service.KeepProcesses()
	given := i.service.Turn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	given.Tell("started", started)
	given.Tell("surface.update", map[string]any{"id": "form", "message": map[string]string{"name": "mail"}})
	given.Tell("surface.waiting", map[string]string{"id": "form", "request": "1"})
	for range 3 {
		readRecording(t, c, r)
	}
	d.config.SurfaceAwake = time.Nanosecond
	if _, err := runner.Stop(ctx, r.execution(), time.Minute); err != nil {
		t.Fatal(err)
	}
	// The first look finds that the Runner stops, and the next one acts on it.
	readAnswers(t, d, r, c)
	if step, _ := c.plan(r, d.config, time.Now()); step != readInput {
		t.Fatal("did not look again", step)
	}
	readAnswers(t, d, r, c)
	deadline := r.turn.Clock.Deadline
	if c.parked || deadline == nil || !r.surface.IsZero() {
		t.Fatal("did not wait for the stopping Runner")
	}
	readAnswers(t, d, r, c)
	if r.turn.Clock.Deadline == nil || !r.turn.Clock.Deadline.Equal(*deadline) {
		t.Fatal("extended stop deadline")
	}
	for _, handoff := range []bool{false, true} {
		if evacuate {
			i.service.Drain(given.Sandbox)
			d.evacuate(ctx)
			if i.service.State(given.Sandbox) != sandbox.Asleep {
				t.Fatal("worker did not evacuate the stopping Runner")
			}
		}
		c.disconnect()
		if handoff {
			if err := i.log.Leave(ctx, r.turn.ID, r.follower.id); err != nil {
				t.Fatal(err)
			}
			d = i.driverWithLog(i.log)
			r = i.claim(d, r.turn.ID)
			d.config.SurfaceAwake = time.Nanosecond
		}
		readAnswers(t, d, r, c)
		if err := d.connect(t.Context(), r, c); err != nil {
			t.Fatal(err)
		}
		if c.parked || c.runner == nil || i.service.State(given.Sandbox) != sandbox.Running || i.service.Activations() != 1 {
			t.Fatalf("did not resume the stopping execution: handoff=%t, parked=%t", handoff, c.parked)
		}
		for range 3 {
			readRecording(t, c, r)
		}
		checkStopWait(t, d, r, c, *deadline)
		readAnswers(t, d, r, c)
		checkStopWait(t, d, r, c, *deadline)
	}
	given.Tell("surface.cancelled", map[string]string{"id": "form", "request": "1"})
	given.Tell("failed", store.Failure{Reason: store.FailureOutputLimit, Message: "limit"})
	readRecording(t, c, r)
	checkStopWait(t, d, r, c, *deadline)
	if got := readRecording(t, c, r).ended; got == nil || !failed(*got, store.FailureOutputLimit) || got.OutcomeUnknown || got.RecordIncomplete {
		t.Fatal(got)
	}
}

func checkStopWait(t *testing.T, d *Driver, r *run, c *connection, until time.Time) {
	t.Helper()
	clock, err := d.store.TurnClock(ctx, r.turn.ID, r.follower.id)
	if err != nil {
		t.Fatal(err)
	}
	for _, seen := range []store.TurnClock{clock, r.turn.Clock} {
		if seen.Replay.Through != 0 || seen.Deadline == nil || !seen.Deadline.Equal(until) {
			t.Errorf("after replay: deadline %v, want %v, target %+v", seen.Deadline, until, seen.Replay)
		}
	}
	if step, _ := c.plan(r, d.config, until); step != checkLimit || c.parked {
		t.Errorf("missed original deadline: step %v, parked %v", step, c.parked)
	}
}

func TestOutputLimitDuringApprovalReplay(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	given := i.service.Turn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	given.Tell("started", started)
	given.Tell("approval.requested", asks)
	for range 2 {
		readRecording(t, c, r)
	}
	readAnswers(t, d, r, c)
	c.disconnect()
	// Adopt sees a stopping Runner with one new event. No answer or
	// surface sleep will trigger a later inspection.
	given.Tell("context.update", map[string]int{"used": 30, "size": 200})
	if _, err := runner.Stop(ctx, r.execution(), time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := d.connect(t.Context(), r, c); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		readRecording(t, c, r)
	}
	if step, _ := c.plan(r, d.config, time.Now()); step != readInput {
		t.Fatal("did not look at the stopping Runner", step)
	}
	readAnswers(t, d, r, c)
	deadline := r.turn.Clock.Deadline
	if deadline == nil {
		t.Fatal("unbounded stop")
	}
	checkStopWait(t, d, r, c, *deadline)
	readAnswers(t, d, r, c)
	checkStopWait(t, d, r, c, *deadline)
	at, failure := r.limit(d.config)
	if !at.Equal(*deadline) || failure.Reason != store.FailureRunner {
		t.Fatal(at, failure)
	}
	c.disconnect()
	d.config.CancelGrace, d.config.Sweep = 400*time.Millisecond, 50*time.Millisecond
	d.giveUp(ctx, r, failure)
	s := checkpoint(t, i, r, 3, 2)
	if !failed(s.Turn, store.FailureRunner) || !s.Turn.OutcomeUnknown || !s.Turn.RecordIncomplete {
		t.Fatal(s.Turn)
	}
}

func TestStoppingAtFirstQuestion(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("approval.requested", asks)
	if _, err := runner.Stop(ctx, r.execution(), time.Minute); err != nil {
		t.Fatal(err)
	}
	c := openRecording(t, d, r, runner, time.Minute)
	readRecording(t, c, r)
	readRecording(t, c, r)
	readAnswers(t, d, r, c)
	if r.turn.Clock.Deadline == nil || r.turn.Clock.Waiting == nil {
		t.Fatal("waits for a person whom the Runner no longer asks")
	}
	until := *r.turn.Clock.Deadline
	readAnswers(t, d, r, c)
	checkStopWait(t, d, r, c, until)
}

func TestRecordReplayAnswerRace(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	given := i.service.Turn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	given.Tell("started", started)
	given.Tell("approval.requested", asks)
	for range 2 {
		readRecording(t, c, r)
	}
	c.disconnect()
	before := checkpoint(t, i, r, 2, 2)
	c = openRecording(t, d, r, runner, time.Minute)
	readRecording(t, c, r)
	acceptOption(t, i, r, "1")
	if !readRecording(t, c, r).replayed || !c.recording.caughtUp() {
		t.Fatal("did not finish on the same stream")
	}
	s := checkpoint(t, i, r, 2, 2)
	if s.Checkpoint.Revision() != before.Checkpoint.Revision()+1 || s.Checkpoint.WriterID != before.Checkpoint.WriterID || s.Clock.Waiting != nil {
		t.Fatalf("wrote more than the answer: %+v", s)
	}
	readAnswers(t, d, r, c)
	if id, option := given.Answered(t); id != "1" || option != "once" {
		t.Fatal(id, option)
	}
	checkConfirmBy(t, d, r, i.answeredAt(r.turn.ID, "1"))
	given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
	readAnswers(t, d, r, c) // The resolution is queued, but not applied yet.
	if c.recording.caughtUp() || checkpoint(t, i, r, 2, 2).Clock.Replay.Through != 3 {
		t.Fatal("lost the newer runner position")
	}
	readRecording(t, c, r)
	readAnswers(t, d, r, c)
	s = checkpoint(t, i, r, 3, 3)
	if given.AnswerCount() != 1 || !s.Requests[0].Resolved || !r.answered.IsZero() || !strings.Contains(string(s.Items[0].Item), "answer-1") {
		t.Fatal("repeated a confirmed answer or lost its public message")
	}
}

func TestRecordReplayAnswerFences(t *testing.T) {
	for _, why := range []string{"cancel", "writer", "stop", "expired", "target"} {
		t.Run(why, func(t *testing.T) {
			i, d, r, runner := recordingTurn(t)
			given := i.service.Turn(t)
			c := openRecording(t, d, r, runner, time.Minute)
			given.Tell("started", started)
			given.Tell("approval.requested", asks)
			for range 2 {
				readRecording(t, c, r)
			}
			c.disconnect()
			c = openRecording(t, d, r, runner, time.Minute)
			readRecording(t, c, r)
			acceptOption(t, i, r, "1")
			cp := checkpoint(t, i, r, 2, 2).Checkpoint
			var err error
			switch why {
			case "cancel":
				_, _, err = i.store.CancelTurn(ctx, r.turn.ID, store.Person{}, "")
			case "writer":
				_, err = i.store.ClaimTurnWriter(ctx, cp, uuid.New())
			case "stop":
				_, err = i.store.RequestStop(ctx, cp, store.StopDecision{Failure: store.Failure{Reason: store.FailureRunner, Message: "stop"}, Deadline: time.Now().Add(-time.Second), ControlSeq: r.execution().Owner.ControlSeq})
			case "expired":
				storetest.Exec(t, i.database, "update turns set control_deadline = now() - interval '1 minute' where id = $1", r.turn.ID)
			case "target":
				_, err = i.store.BeginTurnReplay(ctx, cp, store.ReplayTarget{Through: 3})
			}
			if err != nil {
				t.Fatal(err)
			}
			timer := time.NewTimer(time.Hour)
			defer timer.Stop()
			if err := c.wait(t.Context(), r.follower, timer, time.Now().Add(3*time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := d.apply(ctx, c); err != nil || !c.recording.caughtUp() {
				t.Fatalf("completion = %v", err)
			}
			err = d.handleInput(ctx, r, c)
			if given.AnswerCount() != 0 {
				t.Fatal("delivered after a conflict")
			}
			// Whoever still has the turn acts on what came first.
			switch step, _ := c.plan(r, d.config, time.Now()); why {
			case "cancel":
				if err != nil || step != cancelExecution {
					t.Fatal(err, step)
				}
			case "expired":
				if err != nil || step != checkLimit {
					t.Fatal(err, step)
				}
			default:
				if !errors.Is(err, store.ErrChanged) {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestRecordedInputSweep(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("approval.requested", asks)
	for range 2 {
		readRecording(t, c, r)
	}
	readAnswers(t, d, r, c)
	if r.awaiting != awaitingUser || r.turn.Clock.Deadline != nil {
		t.Fatal("timed a person")
	}
	checkQuietWait(t, d, r, c)
	acceptOption(t, i, r, "1") // No announcement.
	if checkpoint(t, i, r, 2, 2).Clock.Waiting != nil {
		t.Fatal("wait still open")
	}
	d.sweep(ctx)
	select {
	case <-r.follower.answers:
	default:
		t.Fatal("missed the last answer")
	}
	readAnswers(t, d, r, c)
	answered := i.answeredAt(r.turn.ID, "1")
	if given.AnswerCount() != 1 {
		t.Fatal("did not deliver the answer")
	}
	checkConfirmBy(t, d, r, answered)
	// Another question does not change that.
	given.Tell("approval.requested", map[string]any{"id": "2", "options": asks["options"]})
	readRecording(t, c, r)
	checkConfirmBy(t, d, r, answered)
	if step, _ := c.plan(r, d.config, time.Now()); step != readInput {
		t.Fatal(step)
	}
	readAnswers(t, d, r, c)
	checkConfirmBy(t, d, r, answered)
	first := checkpoint(t, i, r, 3, 3)
	if first.Clock.Waiting == nil || given.AnswerCount() != 2 {
		t.Fatal("HTTP 204 was treated as confirmation")
	}
	readAnswers(t, d, r, c)
	if checkpoint(t, i, r, 3, 3).Checkpoint != first.Checkpoint || given.AnswerCount() != 3 {
		t.Fatal("retry changed the database")
	}
	c.disconnect()
	if err := i.log.Leave(ctx, r.turn.ID, r.follower.id); err != nil {
		t.Fatal(err)
	}
	next := i.driverWithLog(i.log)
	owner := i.claim(next, r.turn.ID)
	if _, err := runner.Adopt(ctx, owner.execution()); err != nil {
		t.Fatal(err)
	}
	c = openRecording(t, next, owner, runner, time.Minute)
	if err := next.handleInput(ctx, owner, c); err == nil || given.AnswerCount() != 3 {
		t.Fatal("sent before verification")
	}
	for range 3 {
		readRecording(t, c, owner)
	}
	readAnswers(t, next, owner, c)
	checkConfirmBy(t, next, owner, answered)
	if given.AnswerCount() != 4 {
		t.Fatal("handoff lost the answer")
	}
	for range 4 {
		if id, option := given.Answered(t); id != "1" || option != "once" {
			t.Fatal(id, option)
		}
	}
	if step, _ := c.plan(owner, next.config, answered.Add(next.config.Recovery)); step != checkLimit {
		t.Fatal("unbounded wait", step)
	}
	given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
	readRecording(t, c, owner)
	readAnswers(t, next, owner, c)
	if at, _ := owner.limit(next.config); !at.IsZero() || owner.awaiting != awaitingUser || given.AnswerCount() != 4 {
		t.Fatal("did not resume a plain user wait")
	}
}

func TestRecordedInputSleepingHandoff(t *testing.T) {
	t.Run("restored", func(t *testing.T) { sleepingHandoff(t, true) })
	t.Run("missing", func(t *testing.T) { sleepingHandoff(t, false) })
}

func sleepingHandoff(t *testing.T, keep bool) {
	i, d, r, runner := recordingTurn(t)
	given := i.service.Turn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	if _, err := d.attempt(ctx, r); err != nil {
		t.Fatal(err)
	}
	given.Tell("started", started)
	given.Tell("approval.requested", asks)
	given.Tell("surface.update", map[string]any{"id": "form", "message": map[string]string{"name": "mail"}})
	given.Tell("surface.waiting", map[string]string{"id": "form", "request": "2"})
	for range 4 {
		readRecording(t, c, r)
	}
	given.Tell("context.update", map[string]int{"used": 30, "size": 200})
	readRecording(t, c, r)
	if keep {
		i.service.KeepProcesses()
	}
	d.config.SurfaceAwake = time.Nanosecond
	readAnswers(t, d, r, c)
	if !c.parked || c.recording != nil || c.runner != nil {
		t.Fatal("did not release sleeping turn")
	}
	checkQuietWait(t, d, r, c)
	checkpoint(t, i, r, 5, 4)
	if err := i.log.Leave(ctx, r.turn.ID, r.follower.id); err != nil {
		t.Fatal(err)
	}
	next := i.driverWithLog(i.log)
	owner := i.claim(next, r.turn.ID)
	c = &connection{}
	readAnswers(t, next, owner, c)
	if _, err := next.attempt(ctx, owner); !errors.Is(err, errParked) {
		t.Fatal("woke without an answer", err)
	}
	c.parked = true
	reply := turnrecord.Answer{Reply: json.RawMessage(`{"text":"yes"}`), Message: json.RawMessage(`{"messageId":"surface-message"}`)}
	if _, _, err := i.store.AnswerTurnRequest(ctx, r.turn.ID, "2", reply); err != nil {
		t.Fatal(err)
	}
	readAnswers(t, next, owner, c)
	if c.parked || owner.awaiting != awaitingRunner {
		t.Fatal("did not schedule wake")
	}
	checkConfirmBy(t, next, owner, i.answeredAt(r.turn.ID, "2"))
	err := next.connect(t.Context(), owner, c)
	if !keep {
		if err != nil || c.runner != nil || owner.givenUp == nil || given.AnswerCount() != 0 || i.service.Activations() != 1 || !checkpoint(t, i, owner, 5, 4).Requests[1].Pending() {
			t.Fatal("restarted or confirmed a lost execution", err)
		}
		return
	}
	if err != nil || c.runner == nil {
		t.Fatal("resume", err)
	}
	defer c.disconnect()
	for range 5 {
		readRecording(t, c, owner)
	}
	readAnswers(t, next, owner, c)
	if id, body := given.Replied(t); id != "2" || string(body) != string(reply.Reply) {
		t.Fatal(id, string(body))
	}
	if s := checkpoint(t, i, owner, 5, 4); len(s.Items) != 2 || !s.Requests[1].Pending() || s.Clock.Waiting == nil {
		t.Fatal("premature surface answer")
	}
	c.disconnect()
	given.Tell("surface.answered", map[string]string{"id": "form", "request": "2", "text": "yes"})
	c = openRecording(t, next, owner, runner, time.Minute)
	for range 5 {
		readRecording(t, c, owner)
	}
	if step, _ := c.plan(owner, next.config, time.Now()); step != waitForInput {
		t.Fatal("ignored the outstanding suffix", step)
	}
	readRecording(t, c, owner)
	readAnswers(t, next, owner, c)
	s := checkpoint(t, i, owner, 6, 6)
	if len(s.Items) != 3 || !strings.Contains(string(s.Items[2].Item), "surface-message") || !s.Requests[1].Resolved ||
		owner.awaiting != awaitingUser || s.Clock.Deadline != nil || given.AnswerCount() != 1 || i.service.Activations() != 1 {
		t.Fatalf("wrong result after wake: %+v", s)
	}
}

func TestRecordedInputSleepReservation(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	if _, err := d.attempt(ctx, r); err != nil {
		t.Fatal(err)
	}
	c := openRecording(t, d, r, runner, time.Minute)
	given := i.service.Turn(t)
	given.Tell("started", started)
	for _, id := range []string{"1", "2", "3"} {
		given.Tell("approval.requested", map[string]any{"id": id, "options": asks["options"]})
	}
	for range 4 {
		readRecording(t, c, r)
	}
	idle := func(want bool) {
		t.Helper()
		list, err := i.store.IdleSandboxes(ctx, 1)
		if err != nil || (len(list) == 1) != want {
			t.Fatal("idle", list, err)
		}
		until, err := i.store.BeginSandboxSleep(ctx, r.turn.SessionID, r.turn.SandboxUID, time.Minute)
		if err != nil || until.IsZero() == want {
			t.Fatal("reservation", until, err)
		}
		if want {
			if _, err := i.store.EndSandboxSleep(ctx, r.turn.SessionID, r.turn.SandboxUID, until); err != nil {
				t.Fatal(err)
			}
		}
	}
	idle(true)
	acceptOption(t, i, r, "1")
	idle(false) // Even before the driver reads it.
	acceptOption(t, i, r, "2")
	readAnswers(t, d, r, c)
	if given.AnswerCount() != 2 {
		t.Fatal("missing pending answers")
	}
	checkConfirmBy(t, d, r, i.answeredAt(r.turn.ID, "1"))
	given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
	readRecording(t, c, r)
	readAnswers(t, d, r, c)
	if given.AnswerCount() != 3 {
		t.Fatal("lost the second answer")
	}
	checkConfirmBy(t, d, r, i.answeredAt(r.turn.ID, "2"))
	for _, want := range []string{"1", "2", "2"} {
		if id, _ := given.Answered(t); id != want {
			t.Fatal(id, want)
		}
	}
	idle(false)
	given.Tell("approval.resolved", map[string]string{"id": "2", "outcome": "selected", "option_id": "once"})
	readRecording(t, c, r)
	idle(true)
	if seen, err := d.actor(ctx, r); err != nil || seen.State != sandbox.Running {
		t.Fatal(seen, err)
	}
}

func TestSurfaceSleepRetry(t *testing.T) {
	t.Parallel()
	i := install(t, func(c *Config) {
		c.SurfaceAwake = 150 * time.Millisecond
		c.Sweep = time.Second
	})
	i.service.KeepProcesses()
	d := i.driverWithLog(i.log)
	sleep := blockedSleep{i.service, make(chan string), make(chan struct{}, 1)}
	d.sandboxes = sleep
	i.start(d)
	turn := i.send(d, i.session(store.Agent{}), "ask")
	given := i.service.Turn(t)
	i.service.Operate(given.Sandbox, 2)
	given.Tell("started", started)
	given.Tell("surface.update", map[string]any{"id": "form", "message": map[string]string{"name": "mail"}})
	given.Tell("surface.waiting", map[string]string{"id": "form", "request": "1"})

	sleep.expect(t, given.Sandbox)
	before, err := i.store.FollowTurn(ctx, turn.ID)
	if err != nil || before.Checkpoint.RecordedSeq != 3 {
		t.Fatal("surface not recorded", before.Checkpoint, err)
	}
	for range 2 {
		// A rejected suspension also announces the reservation's release.
		released := time.Now()
		sleep.reply <- struct{}{}
		sleep.expect(t, given.Sandbox)
		if elapsed := time.Since(released); elapsed < d.config.SurfaceAwake {
			t.Errorf("retried sleep after %v, want at least %v", elapsed, d.config.SurfaceAwake)
		}
		after, err := i.store.FollowTurn(ctx, turn.ID)
		if err != nil || after.Checkpoint != before.Checkpoint || after.Clock.Deadline != nil {
			t.Fatal("refused sleep triggered recovery", after.Checkpoint, after.Clock.Deadline, err)
		}
	}
	if i.service.State(given.Sandbox) != sandbox.Asleep {
		t.Fatal("did not sleep when the conflict cleared")
	}
	close(sleep.reply)
	i.answer(turn.ID, "1", json.RawMessage(`{"text":"yes"}`))
	if id, body := given.Replied(t); id != "1" || string(body) != `{"text":"yes"}` {
		t.Fatal(id, string(body))
	}
	given.Tell("surface.answered", map[string]string{"id": "form", "request": "1", "text": "yes"})
	given.Tell("finished", finished)
	if end := i.ended(turn.ID); end.State != store.TurnCompleted || end.RecordedSeq != 5 || i.service.Activations() != 1 {
		t.Fatal("unexpected completion after resume", end.State, end.RecordedSeq, i.service.Activations())
	}
}

func TestRecordedInputSleepExpiry(t *testing.T) {
	t.Parallel()
	// The next sweep comes after the answer has to be confirmed. The reserving
	// Supervisor disappears without attempting Suspend or releasing its lease.
	i := install(t, func(c *Config) {
		c.Sweep = time.Minute
		c.Recovery = 2 * time.Second
	})
	d, _ := i.supervisor()
	turn := i.send(d, i.session(store.Agent{}), "ask")
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("approval.requested", asks)
	given.Tell("approval.requested", map[string]any{"id": "2", "options": asks["options"]})
	i.eventually("both approvals open", func() bool { return i.turn(turn.ID).RecordedSeq == 3 && d.lastSweep.Load() != 0 })
	uid := i.sessionOf(turn.SessionID).SandboxUID
	until, err := i.store.BeginSandboxSleep(ctx, turn.SessionID, uid, 500*time.Millisecond)
	if err != nil || until.IsZero() {
		t.Fatal("sleep reservation", err)
	}
	i.answer(turn.ID, "1", nil)
	deadline := i.answeredAt(turn.ID, "1").Add(i.config.Recovery)
	i.eventually("delivery without another signal", func() bool {
		if !time.Now().Before(deadline) {
			t.Fatal("missed the interval between lease expiry and the deadline")
		}
		return given.AnswerCount() != 0
	})
	if id, option := given.Answered(t); id != "1" || option != "once" || time.Now().Before(until) {
		t.Fatal("unexpected delivery", id, option)
	}
	given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
	i.eventually("confirmation", func() bool { return i.turn(turn.ID).RecordedSeq == 4 })
	time.Sleep(time.Until(deadline) + 100*time.Millisecond)
	s, err := i.store.FollowTurn(ctx, turn.ID)
	if err != nil || s.EndedAt != nil || s.Failure != nil || s.Clock.Waiting == nil || given.AnswerCount() != 1 {
		t.Fatal("did not return to a plain user wait", s.Clock, err)
	}
}

type sleepNotifications struct {
	events.Log
	turn uuid.UUID
}

func (l *sleepNotifications) Announce(ctx context.Context, channel string, id uuid.UUID) error {
	l.turn = id
	return l.Log.Announce(ctx, channel, id)
}

func TestRecordedInputDuringSleep(t *testing.T) {
	for _, test := range []struct {
		name      string
		pressure  bool
		refused   bool
		remaining requestWait
	}{
		{"reclaim", true, false, noWait},
		{"idle", false, false, noWait},
		{"refused with another approval open", true, true, awaitingUser},
	} {
		t.Run(test.name, func(t *testing.T) {
			i, d, r, runner := recordingTurn(t)
			if test.refused {
				d.config.Recovery = 4 * time.Second // Less than the lease of a sleep.
			}
			i.service.KeepProcesses()
			if _, err := d.attempt(ctx, r); err != nil {
				t.Fatal(err)
			}
			c := openRecording(t, d, r, runner, time.Minute)
			given := i.service.Turn(t)
			given.Tell("started", started)
			given.Tell("approval.requested", asks)
			for range 2 {
				readRecording(t, c, r)
			}
			if test.remaining == awaitingUser {
				given.Tell("approval.requested", map[string]any{"id": "2", "options": asks["options"]})
				readRecording(t, c, r)
			}
			if test.refused {
				i.service.Operate(given.Sandbox, 1)
			}
			readAnswers(t, d, r, c)
			checkQuietWait(t, d, r, c)
			execution := r.execution()
			notices := &sleepNotifications{Log: i.log}
			other := i.driverWithLog(notices)
			other.sandboxes = afterSandboxRead{i.service, func() {
				// The reservation is committed but the actor is still running.
				acceptOption(t, i, r, "1")
				readAnswers(t, d, r, c)
				if given.AnswerCount() != 0 || !c.recording.current.record.Requests()[0].Pending() {
					t.Fatal("lost or delivered an answer before Suspend")
				}
				checkConfirmBy(t, d, r, i.answeredAt(r.turn.ID, "1"))
				if test.refused {
					confirm, _ := r.limit(d.config)
					step, wake := c.plan(r, d.config, time.Now())
					if !confirm.Before(c.sleepExpiry) || step != waitForInput || !wake.Equal(confirm) {
						t.Fatal("lease displaced confirmation deadline", confirm, wake)
					}
				} else {
					// The stream can close before the sleep reservation is released.
					c.disconnect()
					readAnswers(t, d, r, c)
					step, wake := c.plan(r, d.config, time.Now())
					if step != waitForInput || wake.IsZero() || !wake.Equal(c.sleepExpiry) {
						t.Fatal("expected to wait for release before reconnecting", step, wake)
					}
				}
			}}
			err := other.sleepSandbox(ctx, r.turn.SessionID, given.Sandbox, r.turn.SandboxUID, test.pressure)
			if notices.turn != r.turn.ID {
				t.Fatal("did not announce the held answer on release", notices.turn)
			}
			if test.refused {
				if !errors.Is(err, sandbox.ErrOperating) {
					t.Fatal("slept against the refusal", err)
				}
				d.sweep(ctx)
				select {
				case <-r.follower.answers:
				default:
					t.Fatal("no retry after a refused sleep")
				}
			} else {
				if err != nil || i.service.State(given.Sandbox) != sandbox.Asleep {
					t.Fatal("did not sleep with the answer pending", err)
				}
				readAnswers(t, d, r, c)
				if step, _ := c.plan(r, d.config, time.Now()); step != attachRunner {
					t.Fatal("release did not allow resume", step)
				}
				if err := d.connect(t.Context(), r, c); err != nil || c.runner == nil {
					t.Fatal("resume", err)
				}
				for range 2 {
					readRecording(t, c, r)
				}
			}
			readAnswers(t, d, r, c)
			if id, option := given.Answered(t); id != "1" || option != "once" || r.execution() != execution || !c.sleepExpiry.IsZero() {
				t.Fatal("wrong delivery after sleep", id, option, r.turn.Clock)
			}
			checkConfirmBy(t, d, r, i.answeredAt(r.turn.ID, "1"))
			given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
			readRecording(t, c, r)
			readAnswers(t, d, r, c)
			if given.AnswerCount() != 1 || !r.answered.IsZero() || r.awaiting != test.remaining {
				t.Fatal("did not settle the pending answer")
			}
		})
	}
}

func TestRecordedInputGuards(t *testing.T) {
	for _, why := range []string{"cancel", "quarantine", "different question", "different waiting ID"} {
		t.Run(why, func(t *testing.T) {
			i, d, r, runner := recordingTurn(t)
			given := i.service.Turn(t)
			c := openRecording(t, d, r, runner, time.Minute)
			given.Tell("started", started)
			readRecording(t, c, r)
			if why == "different waiting ID" {
				given.Tell("approval.requested", map[string]any{"id": "2", "options": asks["options"]})
				data, _ := json.Marshal(asks)
				applyPacket(t, c, packet(2, "approval.requested", string(data)))
			} else {
				given.Tell("approval.requested", asks)
				readRecording(t, c, r)
			}
			acceptOption(t, i, r, "1")
			var want error
			switch why {
			case "cancel":
				if _, _, err := i.store.CancelTurn(ctx, r.turn.ID, store.Person{}, ""); err != nil {
					t.Fatal(err)
				}
			case "quarantine":
				cp := checkpoint(t, i, r, 2, 2).Checkpoint
				if _, err := i.store.RequestStop(ctx, cp, store.StopDecision{Failure: store.Failure{Reason: store.FailureRunner, Message: "stop"}, Deadline: time.Now().Add(-time.Second), ControlSeq: r.execution().Owner.ControlSeq}); err != nil {
					t.Fatal(err)
				}
				want = store.ErrChanged
			case "different question":
				storetest.Exec(t, i.database, `update turn_requests set request = '{"id":"1","options":[{"id":"other"}]}' where turn_id=$1`, r.turn.ID)
				want = turnrecord.ErrConflict
			case "different waiting ID":
				want = turnrecord.ErrConflict
			}
			if err := d.handleInput(ctx, r, c); !errors.Is(err, want) || given.AnswerCount() != 0 {
				t.Fatal("unsafe delivery", given.AnswerCount(), err)
			}
		})
	}
}
