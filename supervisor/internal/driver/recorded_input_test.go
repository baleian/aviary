package driver

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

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
	c = openRecording(t, d, r, runner, time.Minute)
	readRecording(t, c, r)
	before := checkpoint(t, i, r, 2, 2)
	if before.Clock.Replay.Through != 2 || before.Clock.Deadline == nil {
		t.Fatal(before.Clock)
	}
	acceptOption(t, i, r, "1")
	if !readRecording(t, c, r).replayed || !c.recording.caughtUp() {
		t.Fatal("did not finish on the same stream")
	}
	s := checkpoint(t, i, r, 2, 2)
	if s.Checkpoint.Revision() != before.Checkpoint.Revision()+2 || s.Checkpoint.WriterID != before.Checkpoint.WriterID ||
		s.Clock.Replay.Through != 0 || s.Clock.Waiting != nil || s.Clock.Deadline == nil || !s.Clock.Deadline.Equal(*before.Clock.Deadline) ||
		!c.recording.current.record.Requests()[0].Pending() || r.turn.Clock.Waiting != nil {
		t.Fatalf("completion lost the answer or its deadline: %+v", s)
	}
	readAnswers(t, d, r, c)
	if id, option := given.Answered(t); id != "1" || option != "once" {
		t.Fatal(id, option)
	}
	given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
	readAnswers(t, d, r, c) // The resolution is queued, but not applied yet.
	if c.recording.caughtUp() || checkpoint(t, i, r, 2, 2).Clock.Replay.Through != 3 {
		t.Fatal("lost the newer runner position")
	}
	readRecording(t, c, r)
	readAnswers(t, d, r, c)
	s = checkpoint(t, i, r, 3, 3)
	if given.AnswerCount() != 1 || !s.Requests[0].Resolved || s.Clock.Deadline != nil || !strings.Contains(string(s.Items[0].Item), "answer-1") {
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
				_, err = i.store.BeginTurnReplay(ctx, cp, store.ReplayTarget{Through: 3}, nil)
			}
			if err != nil {
				t.Fatal(err)
			}
			timer := time.NewTimer(time.Hour)
			defer timer.Stop()
			if err := c.wait(t.Context(), r.follower, timer, time.Now().Add(3*time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := d.apply(ctx, c); !errors.Is(err, store.ErrChanged) {
				t.Fatalf("completion = %v", err)
			}
			if err := d.handleInput(ctx, r, c); err == nil || given.AnswerCount() != 0 || checkpoint(t, i, r, 2, 2).Clock.Replay.Through == 0 {
				t.Fatal("accepted a stale replay or delivered after a conflict")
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
	if given.AnswerCount() != 1 || r.turn.Clock.Deadline != nil {
		t.Fatal("MaxTurn should still be running")
	}
	given.Tell("approval.requested", map[string]any{"id": "2", "options": asks["options"]})
	readRecording(t, c, r)
	if r.turn.Clock.Deadline == nil {
		t.Fatal("paused MaxTurn without bounding the pending answer")
	}
	if step, _ := c.plan(r, d.config, time.Now()); step != readInput {
		t.Fatal(step)
	}
	readAnswers(t, d, r, c)
	first := checkpoint(t, i, r, 3, 3)
	if first.Clock.Deadline == nil || first.Clock.Waiting == nil || given.AnswerCount() != 2 {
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
	if at, _ := owner.limit(next.config); !at.Equal(*first.Clock.Deadline) || given.AnswerCount() != 4 {
		t.Fatal("handoff restarted the deadline", at)
	}
	for range 4 {
		if id, option := given.Answered(t); id != "1" || option != "once" {
			t.Fatal(id, option)
		}
	}
	if step, _ := c.plan(owner, next.config, *first.Clock.Deadline); step != checkLimit {
		t.Fatal("unbounded wait", step)
	}
	given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
	readRecording(t, c, owner)
	readAnswers(t, next, owner, c)
	if owner.turn.Clock.Deadline != nil || owner.awaiting != awaitingUser || given.AnswerCount() != 4 {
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
	given.Tell("resources.update", map[string]int{"used": 1})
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
	if c.parked || owner.awaiting != awaitingRunner || owner.turn.Clock.Deadline == nil {
		t.Fatal("did not schedule wake")
	}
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
	idle(false) // Even before the driver starts a deadline.
	acceptOption(t, i, r, "2")
	readAnswers(t, d, r, c)
	first := r.turn.Clock.Deadline
	if first == nil || given.AnswerCount() != 2 {
		t.Fatal("missing pending answers")
	}
	given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
	readRecording(t, c, r)
	readAnswers(t, d, r, c)
	if r.turn.Clock.Deadline == nil || !r.turn.Clock.Deadline.Equal(*first) || given.AnswerCount() != 3 {
		t.Fatal("second answer lost its deadline")
	}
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
