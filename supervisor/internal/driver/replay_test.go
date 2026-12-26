package driver

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/metrics"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/sandbox/runnertest"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
	"aviary/supervisor/internal/turnrecord"
)

func readRecording(t *testing.T, c *connection, r *run) recordChange {
	t.Helper()
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	if err := c.wait(t.Context(), r.follower, timer, time.Now().Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	event := c.next
	c.next = sandbox.Event{}
	defer c.stream.release(event)
	return applyPacket(t, c, event)
}

func TestRecordReplayHandoff(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("message.delta", map[string]string{"text": "he", "message_id": "m"})
	middle := strings.Repeat("가", 24<<10)
	given.Tell("message.delta", map[string]string{"text": middle, "message_id": "m"})
	given.Tell("message.delta", map[string]string{"text": "llo", "message_id": "m"})
	for range 4 {
		readRecording(t, c, r)
	}
	before := checkpoint(t, i, r, 3, 3)
	c.disconnect()
	if err := i.log.Leave(ctx, r.turn.ID, r.follower.id); err != nil {
		t.Fatal(err)
	}
	next := i.driverWithLog(i.log)
	owner := i.claim(next, r.turn.ID)
	if _, err := runner.Adopt(ctx, owner.execution()); err != nil {
		t.Fatal(err)
	}
	given.Tell("resources.update", map[string]int{"used": 1})
	given.Tell("finished", map[string]any{"stop_reason": "end_turn", "usage": store.Usage{TotalTokens: 5, InputTokens: 3, OutputTokens: 2}})
	other := openRecording(t, next, owner, runner, time.Minute)
	claimed := checkpoint(t, i, owner, 3, 3).Checkpoint
	other.input = true
	for j := 1; j <= 5; j++ {
		if step, _ := other.plan(owner, next.config, time.Now()); step != waitForInput {
			t.Fatalf("step before catch-up = %v", step)
		}
		got := readRecording(t, other, owner)
		if got.replayed != (j <= 3) || got.ended != nil || got.startup != 0 {
			t.Fatalf("event %d: %+v", j, got)
		}
		if s := checkpoint(t, i, owner, 3, 3); s.Checkpoint != claimed || !s.Turn.StartedAt.Equal(*before.Turn.StartedAt) {
			t.Fatal("replayed committed events")
		}
	}
	got := readRecording(t, other, owner)
	if got.ended == nil || got.ended.State != store.TurnCompleted || got.ended.Usage == nil || got.ended.Usage.TotalTokens != 5 {
		t.Fatalf("end = %+v", got.ended)
	}
	s := checkpoint(t, i, owner, 6, 4)
	status, err := runner.Inspect(ctx, owner.execution())
	if err != nil || status.Through != int64(s.Checkpoint.RecordedSeq) ||
		status.Generation.Bytes != s.Checkpoint.GeneratedBytes || status.Generation.Bytes <= before.Checkpoint.GeneratedBytes {
		t.Fatalf("runner and checkpoint after handoff: %+v, %+v, %v", status, s.Checkpoint, err)
	}
	if s.Turn.RecordIncomplete || len(s.Items) != 1 || string(s.Items[0].Item) != `{"text":"he`+middle+`llo","type":"message"}` || i.service.Activations() != 1 {
		t.Fatal("wrong replay or activation count")
	}
	if _, err := other.accept(ctx, packet(7, "resources.update", "{}"), time.Now()); !errors.Is(err, store.ErrTurnEnded) {
		t.Fatal(err)
	}
}

// recordLong saves pieces of one message through the driver, and returns the
// events that the runner has dropped then.
func recordLong(t *testing.T, d *Driver, c *connection, given *runnertest.Turn, pieces int) int {
	t.Helper()
	for range pieces {
		given.Tell("message.delta", map[string]string{"text": longPiece, "message_id": "m"})
		applyNext(t, d, c)
	}
	return given.Confirmed()
}

// Each piece is saved by itself, and fifteen are more than confirmBytes.
var longPiece = strings.Repeat("가", 24<<10)

// The runner drops what is saved, a part at a time. Whoever takes the turn
// over is told only the rest again, and goes on from the database.
func TestTakeoverAfterConfirmation(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	given := i.service.Turn(t)
	given.Tell("started", started)
	applyNext(t, d, c)
	if n := recordLong(t, d, c, given, 14); n != 0 {
		t.Fatalf("dropped %d events after less than a part", n)
	}
	if n := recordLong(t, d, c, given, 3); n != 16 {
		t.Fatalf("dropped %d events, want what was saved with the fifteenth piece", n)
	}
	saved := checkpoint(t, i, r, 18, 18).Checkpoint
	c.disconnect()

	// Without the rest of the history the digest cannot match.
	status, err := runner.Inspect(ctx, r.execution())
	if err != nil || status.After != 16 {
		t.Fatalf("status = %+v, %v", status, err)
	}
	status.Digest[0]++
	other := &connection{}
	if err := other.openRecord(t.Context(), d, r, runner, status, time.Minute); err != nil {
		t.Fatal(err)
	}
	nextOutput(t, other)
	if _, err := d.apply(ctx, other); err != nil {
		t.Fatal(err)
	}
	nextOutput(t, other)
	if _, err := d.apply(ctx, other); !errors.Is(err, turnrecord.ErrConflict) {
		t.Fatalf("went on from another history: %v", err)
	}
	other.disconnect()
	status.After, status.Through = 18, 18
	if err := other.openRecord(t.Context(), d, r, runner, status, time.Minute); !errors.Is(err, turnrecord.ErrConflict) {
		t.Fatalf("went on from another history with nothing left of it: %v", err)
	}

	if err := i.log.Leave(ctx, r.turn.ID, r.follower.id); err != nil {
		t.Fatal(err)
	}
	next := i.driverWithLog(i.log)
	owner := i.claim(next, r.turn.ID)
	if _, err := runner.Adopt(ctx, owner.execution()); err != nil {
		t.Fatal(err)
	}
	c = openRecording(t, next, owner, runner, time.Minute)
	for range 2 {
		if !readRecording(t, c, owner).replayed {
			t.Fatal("took a saved event for a new one")
		}
	}
	given.Tell("message.delta", map[string]string{"text": "end", "message_id": "m"})
	if change := readRecording(t, c, owner); change.replayed || change.output == nil || change.output.Begins {
		t.Fatalf("the next piece = %+v", change)
	}
	given.Tell("finished", finished)
	if ended := readRecording(t, c, owner).ended; ended == nil || ended.State != store.TurnCompleted || ended.RecordIncomplete {
		t.Fatalf("ended turn = %+v", ended)
	}
	got := checkpoint(t, i, owner, 20, 19)
	if want := `{"text":"` + strings.Repeat(longPiece, 17) + `end","type":"message"}`; len(got.Items) != 1 || string(got.Items[0].Item) != want {
		t.Fatal("the message is not whole")
	}
	if got.Checkpoint.GeneratedBytes <= saved.GeneratedBytes {
		t.Fatal("the count of bytes did not go on")
	}
}

// A runner keeps what it was not told is saved. However often writers stop
// before they tell it, the next one does.
func TestConfirmationAfterTakeovers(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	given := i.service.Turn(t)
	given.Tell("started", started)
	for attempt := range 3 {
		c := openRecording(t, d, r, runner, time.Minute)
		for c.recording.current.through < c.recording.target.Through || c.recording.repeated != nil {
			applyNext(t, d, c)
		}
		if n := recordLong(t, d, c, given, 6); (n > 0) != (attempt == 2) {
			t.Fatalf("writer %d left %d events dropped", attempt, n)
		}
		c.disconnect()
	}
}

// Many small events fill a runner too, long before their bytes are many.
func TestConfirmationOfSmallEvents(t *testing.T) {
	for _, kind := range []string{"message.delta", "tool.call"} {
		t.Run(kind, func(t *testing.T) {
			i, d, r, runner := recordingTurn(t)
			c := openRecording(t, d, r, runner, time.Minute)
			given := i.service.Turn(t)
			given.Tell("started", started)
			const last = 4000
			for n := 2; n <= last; n++ {
				given.Tell(kind, map[string]string{"id": strconv.Itoa(n), "text": "x"})
			}
			for c.recording.current.through < last {
				applyNext(t, d, c)
			}
			if n := given.Confirmed(); n < last/2 {
				t.Fatalf("dropped %d of %d events", n, last)
			}
		})
	}
}

// The log keeps the last outputs of a long turn. Whoever needs more reads
// the record.
func TestLogOfALongTurn(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	given := i.service.Turn(t)
	given.Tell("started", started)
	applyNext(t, d, c)
	const pieces = 70 // about 5 MiB
	recordLong(t, d, c, given, pieces)
	next, err := i.events.Read(ctx, r.turn.ID, events.OutputID(1), 0)
	if err != nil || len(next) == 0 {
		t.Fatal(next, err)
	}
	if _, err := next[0].SequenceAfter(1); !errors.Is(err, events.ErrGap) {
		t.Fatalf("the log still has output %s", next[0].ID)
	}
	if last, err := i.events.Tail(ctx, r.turn.ID); err != nil || last != events.OutputID(pieces+1) {
		t.Fatal(last, err)
	}
}

// A runner holds its harness back if nobody tells it what is saved, so a
// lost confirmation counts as a lost runner. The next connection tells it
// again. The lost one can still arrive, even while that opens.
func TestLostConfirmation(t *testing.T) {
	t.Run("never arrives", func(t *testing.T) { loseConfirmation(t, false) })
	t.Run("arrives late", func(t *testing.T) { loseConfirmation(t, true) })
}

func loseConfirmation(t *testing.T, arrives bool) {
	i := install(t)
	target := i.service.Runners.Runner("actor")
	var confirmations, streams atomic.Int32
	var late atomic.Pointer[http.Request]
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		body, _ := io.ReadAll(req.Body)
		req.Body = io.NopCloser(bytes.NewReader(body))
		if bytes.HasPrefix(body, []byte(`{"confirm"`)) && confirmations.Add(1) == 1 {
			late.Store(req.Clone(ctx))
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if bytes.HasPrefix(body, []byte(`{"events"`)) {
			streams.Add(1)
			// The writer has read the status by now.
			if lost := late.Swap(nil); lost != nil && arrives {
				target.ServeHTTP(httptest.NewRecorder(), lost)
			}
		}
		target.ServeHTTP(w, req)
	}))
	t.Cleanup(server.Close)
	session := i.idle()
	name := sandbox.ID("", session.ID)
	driver := New(i.config, delayedRunner{i.service, name, sandbox.RunnerAt(server.URL)}, i.store, i.events, metrics.New(nil))
	i.start(driver)
	turn := i.send(driver, session, "a long answer")
	given := i.service.Turn(t)
	given.Tell("started", started)
	for range 20 {
		given.Tell("message.delta", map[string]string{"text": longPiece})
	}
	given.Tell("finished", finished)
	if ended := i.ended(turn.ID); ended.State != store.TurnCompleted || ended.RecordIncomplete {
		t.Fatalf("ended turn = %+v, failure = %+v", ended, ended.Failure)
	}
	if n := confirmations.Load(); n < 2 || streams.Load() < 2 || given.Confirmed() == 0 {
		t.Fatalf("%d confirmations over %d streams, %d events dropped", n, streams.Load(), given.Confirmed())
	}
	if got := i.items(turn.ID); got != `[{"text":"`+strings.Repeat(longPiece, 20)+`","type":"message"}]` {
		t.Fatal("the message is not whole")
	}
}

func TestRecordReplayRange(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	applyPacket(t, c, packet(1, "started", "{}"))
	applyPacket(t, c, packet(2, "message.delta", `{"text":"a"}`))
	c.disconnect()
	for _, test := range []struct {
		after, through int64
		reason         sandbox.Rejection
	}{
		{0, 1, sandbox.ReplayAhead}, {3, 4, sandbox.ReplayGap},
	} {
		status := sandbox.ExecutionStatus{Execution: r.execution(), State: sandbox.Active, After: test.after, Through: test.through}
		if err := c.openRecord(ctx, d, r, runner, status, time.Minute); !refused(err, test.reason) {
			t.Fatalf("range %+v: %v", test, err)
		}
	}
	status := sandbox.ExecutionStatus{Execution: r.execution(), State: sandbox.Finished, Through: 2}
	if err := c.openRecord(ctx, d, r, runner, status, time.Minute); !errors.Is(err, turnrecord.ErrConflict) {
		t.Fatal(err)
	}
	status.Execution.ExecutionID = uuid.New()
	status.Through++
	if err := c.openRecord(ctx, d, r, runner, status, time.Minute); !errors.Is(err, turnrecord.ErrConflict) {
		t.Fatal(err)
	}
	checkpoint(t, i, r, 2, 2)
}

func TestRecordReplayDiscontinuity(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	given := i.service.Turn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	a := packet(1, "started", "{}")
	b := packet(2, "plan.update", `{"version":1}`)
	last := packet(3, "plan.update", `{"version":2}`)
	tail := packet(4, "resources.update", "{}")
	for _, e := range []sandbox.Event{a, b, last} {
		given.Tell(e.Name, e.Data)
		readRecording(t, c, r)
	}
	if err := c.recording.flush(ctx); err != nil {
		t.Fatal(err)
	}
	saved := checkpoint(t, i, r, 3, 3).Checkpoint
	c.disconnect()
	for _, test := range []struct {
		name   string
		stream []sandbox.Event
	}{
		{"duplicate before checkpoint", []sandbox.Event{a, b, b}},
		{"gap before checkpoint", []sandbox.Event{a, last}},
		{"changed overwritten plan", []sandbox.Event{a, packet(2, "plan.update", `{"version":0}`), last}},
		{"duplicate checkpoint", []sandbox.Event{a, b, last, last}},
		{"gap after checkpoint", []sandbox.Event{a, b, last, packet(5, "resources.update", "{}")}},
		{"duplicate after checkpoint", []sandbox.Event{a, b, last, tail, tail}},
		{"changed after checkpoint", []sandbox.Event{a, b, last, tail, packet(4, "resources.update", `{"used":3}`)}},
		{"premature terminal", []sandbox.Event{a, packet(2, "failed", "{}")}},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := openRecording(t, d, r, runner, time.Minute)
			for j, e := range test.stream {
				_, err := c.accept(ctx, e, time.Now())
				if j < len(test.stream)-1 && err != nil || j == len(test.stream)-1 && !errors.Is(err, turnrecord.ErrConflict) {
					t.Fatalf("event %d: %v", e.Seq, err)
				}
			}
			if err := c.recording.flush(ctx); !errors.Is(err, turnrecord.ErrConflict) {
				t.Fatal(err)
			}
			if checkpoint(t, i, r, 3, 3).Checkpoint != saved {
				t.Fatal("advanced through a conflict")
			}
		})
	}
}

func TestRecordReplayAfterRollback(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	given := i.service.Turn(t)
	given.Tell("started", started)
	readRecording(t, c, r)
	storetest.Exec(t, i.database, `alter table turn_items add constraint reject_output check (false)`)
	e := packet(2, "message.delta", `{"text":"once"}`)
	given.Tell(e.Name, e.Data)
	if _, err := c.accept(ctx, e, time.Now()); err == nil {
		t.Fatal("save succeeded")
	}
	c.disconnect()
	if len(checkpoint(t, i, r, 1, 1).Items) != 0 {
		t.Fatal("partial save")
	}
	storetest.Exec(t, i.database, `alter table turn_items drop constraint reject_output`)
	c = openRecording(t, d, r, runner, time.Minute)
	if !readRecording(t, c, r).replayed || readRecording(t, c, r).replayed || !c.recording.caughtUp() {
		t.Fatal("incorrect recovery")
	}
	s := checkpoint(t, i, r, 2, 2)
	if len(s.Items) != 1 || !strings.Contains(string(s.Items[0].Item), `"once"`) {
		t.Fatal("wrong output")
	}
}

func TestRecordReplayWireGap(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	applyPacket(t, c, packet(1, "started", "{}"))
	c.disconnect()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "id: 1\nevent: started\ndata: {}\n\nid: 3\nevent: message.delta\ndata: {\"text\":\"lost\"}\n\n")
	}))
	defer server.Close()
	status := sandbox.ExecutionStatus{Execution: r.execution(), State: sandbox.Active, Through: 3}
	if err := c.openRecord(t.Context(), d, r, sandbox.RunnerAt(server.URL), status, time.Minute); err != nil {
		t.Fatal(err)
	}
	c.input = true
	if !readRecording(t, c, r).replayed {
		t.Fatal("prefix reapplied")
	}
	until := c.recording.progressAt.Add(d.config.CancelGrace)
	if step, wake := c.plan(r, d.config, until.Add(-1)); step != waitForInput || !wake.Equal(until) {
		t.Fatal(step, wake)
	}
	if step, _ := c.plan(r, d.config, until); step != replayStalled {
		t.Fatal(step)
	}
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	err := c.wait(t.Context(), r.follower, timer, time.Now().Add(3*time.Second))
	if !errors.Is(err, sandbox.ErrInvalidEvent) || !errors.Is(err, turnrecord.ErrConflict) {
		t.Fatal(err)
	}
	if err := disconnected(r, err); err != nil || r.givenUp == nil {
		t.Fatal("kept retrying a gap", err)
	}
	checkpoint(t, i, r, 1, 1)
}

func TestRecordReplayRequests(t *testing.T) {
	i, d, r, runner := recordingAs(t, store.Person{Issuer: "i", Subject: "ada"})
	c := openRecording(t, d, r, runner, time.Minute)
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("approval.requested", asks)
	given.Tell("surface.update", map[string]any{"id": "form", "message": map[string]string{"name": "email"}})
	given.Tell("surface.waiting", map[string]string{"id": "form", "request": "2"})
	for range 3 {
		readRecording(t, c, r)
	}
	checkpoint(t, i, r, 2, 2)
	readRecording(t, c, r)
	if len(checkpoint(t, i, r, 4, 4).Requests) != 2 {
		t.Fatal("missing surface")
	}
	c.disconnect()
	answer := turnrecord.Answer{OptionID: "once", Message: json.RawMessage(`{"messageId":"m"}`), By: &turnrecord.Person{Issuer: "i", Subject: "ada"}}
	if _, _, err := i.store.AnswerTurnRequest(ctx, r.turn.ID, "1", answer); err != nil {
		t.Fatal(err)
	}
	given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
	given.Tell("surface.cancelled", map[string]string{"id": "form", "request": "2"})
	c = openRecording(t, d, r, runner, time.Minute)
	c.input = true
	for range 4 {
		if !readRecording(t, c, r).replayed {
			t.Fatal("reapplied question")
		}
	}
	if c.recording.caughtUp() {
		t.Fatal("delivered before reading resolutions")
	}
	readRecording(t, c, r)
	s := checkpoint(t, i, r, 5, 5)
	if !s.Requests[0].Resolved || !s.Requests[1].Waiting() || s.Turn.WaitingSince == nil {
		t.Fatal("lost pending surface")
	}
	readRecording(t, c, r)
	s = checkpoint(t, i, r, 6, 6)
	if !s.Requests[1].Cancelled || s.Turn.WaitingSince != nil {
		t.Fatal("lost cancellation")
	}
	if step, _ := c.plan(r, d.config, time.Now()); step != readInput {
		t.Fatal(step)
	}
	c.disconnect()
	c = openRecording(t, d, r, runner, time.Minute)
	for range 6 {
		readRecording(t, c, r)
	}
	if !c.recording.caughtUp() || checkpoint(t, i, r, 6, 6).Checkpoint != s.Checkpoint {
		t.Fatal("resolution replay changed state")
	}
	given.Tell("finished", finished)
	if end := readRecording(t, c, r).ended; end == nil || end.State != store.TurnCompleted {
		t.Fatalf("finish after replay: %+v", end)
	}
	after := checkpoint(t, i, r, 7, 6)
	if !reflect.DeepEqual(after.Requests, s.Requests) || !reflect.DeepEqual(after.Items, s.Items) || after.Turn.WaitingSince != nil {
		t.Fatal("finish changed the replayed approval or surface")
	}
}

func TestRecordReplayDeadlineAcrossDisconnects(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	applyPacket(t, c, packet(1, "started", "{}"))
	applyPacket(t, c, packet(2, "approval.requested", `{"id":"1","options":[{"id":"once"}]}`))
	c.disconnect()
	if err := r.refresh(ctx, d); err != nil {
		t.Fatal(err)
	}
	if at, _ := r.limit(d.config); !at.IsZero() {
		t.Fatal("expected paused MaxTurn", at)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, `id: 1
event: started
data: {}

id: 2
event: approval.requested
data: {"id":"1","options":[{"id":"once"}]}

`)
	}))
	defer server.Close()
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	var first time.Time
	for attempt := range 3 {
		if attempt == 2 {
			if err := i.log.Leave(ctx, r.turn.ID, r.follower.id); err != nil {
				t.Fatal(err)
			}
			d = i.driverWithLog(i.log)
			r = i.claim(d, r.turn.ID)
			if _, err := runner.Adopt(ctx, r.execution()); err != nil {
				t.Fatal(err)
			}
		}
		before := checkpoint(t, i, r, 2, 2).Checkpoint
		r.awaiting = awaitingUser
		status := sandbox.ExecutionStatus{Execution: r.execution(), State: sandbox.Active, Through: 3}
		if err := c.openRecord(t.Context(), d, r, sandbox.RunnerAt(server.URL), status, time.Minute); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			readRecording(t, c, r)
		}
		if c.recording.caughtUp() {
			t.Fatal("missing advertised event")
		}
		if attempt > 0 {
			if c.recording.saved != before {
				t.Fatalf("attempt %d wrote the same range again", attempt)
			}
			if step, at := c.plan(r, d.config, first); step != checkLimit {
				t.Fatalf("attempt %d still waiting at original limit, next wake %v later", attempt, at.Sub(first))
			}
		}
		err := c.wait(t.Context(), r.follower, timer, time.Now().Add(3*time.Second))
		if !errors.Is(err, errDisconnected) {
			t.Fatal(err)
		}
		c.disconnect()
		if err := disconnected(r, err); err != nil {
			t.Fatal(err)
		}
		// The question can be over by the event that is missing.
		since := time.Now()
		if err := d.startRecovery(ctx, r, since); err != nil {
			t.Fatal(err)
		}
		if attempt == 0 {
			if first = since.Add(d.config.Recovery).Truncate(time.Microsecond); r.turn.Clock.Deadline == nil {
				t.Fatal("no recovery deadline")
			}
		}
		clock, err := i.store.TurnClock(ctx, r.turn.ID, r.follower.id)
		if err != nil || clock.Deadline == nil || !clock.Deadline.Equal(first) || clock.Replay.Through != 3 {
			t.Fatalf("attempt %d durable clock %+v, %v", attempt, clock, err)
		}
		c.input = true
		if step, _ := c.plan(r, d.config, time.Now()); step != attachRunner {
			t.Fatalf("attempt %d processed input before replay", attempt)
		}
	}
}

func TestRecordReplayFinishBeforeCatchUp(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("message.delta", map[string]string{"text": "saved"})
	readRecording(t, c, r)
	readRecording(t, c, r)
	before := checkpoint(t, i, r, 2, 2).Checkpoint
	c.disconnect()
	given.Tell("message.delta", map[string]string{"text": "missing"})
	c = openRecording(t, d, r, runner, time.Minute)
	readRecording(t, c, r)
	readRecording(t, c, r)
	if c.recording.repeated != nil || c.recording.caughtUp() {
		t.Fatal("expected a verified prefix and an unread suffix")
	}
	c.disconnect()
	d.config.CancelGrace, d.config.Sweep = 400*time.Millisecond, 50*time.Millisecond
	d.giveUp(ctx, r, store.Failure{Reason: store.FailureTimedOut, Message: "expired"})
	s := checkpoint(t, i, r, 2, 2)
	if s.Checkpoint.GeneratedBytes != before.GeneratedBytes || s.Checkpoint.GeneratedBytes == 0 {
		t.Fatal("ending without a terminal event changed the committed byte count")
	}
	if !failed(s.Turn, store.FailureTimedOut) || !s.Turn.OutcomeUnknown || !s.Turn.RecordIncomplete {
		t.Fatalf("stop before catch-up = %+v", s.Turn)
	}
}

func TestRecordReplayWaitStartsDuringCatchUp(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("approval.requested", asks)
	given.Tell("context.update", map[string]int{"used": 30, "size": 200})
	c := openRecording(t, d, r, runner, time.Minute)
	readRecording(t, c, r)
	if s := checkpoint(t, i, r, 1, 1); s.Clock.Deadline != nil || s.Clock.Replay.Through != 3 {
		t.Fatalf("running clock = %+v", s.Clock)
	}
	readRecording(t, c, r)
	c.disconnect()
	if err := d.startRecovery(ctx, r, time.Now()); err != nil {
		t.Fatal(err)
	}
	waiting := checkpoint(t, i, r, 2, 2)
	if waiting.Clock.Deadline == nil || waiting.Clock.Waiting == nil || waiting.Clock.Replay.Through != 3 {
		t.Fatalf("paused clock = %+v", waiting.Clock)
	}
	first := *waiting.Clock.Deadline
	given.Tell("context.update", map[string]int{"used": 45, "size": 200})
	c = openRecording(t, d, r, runner, time.Minute)
	revision := c.recording.saved.Revision()
	if clock := r.turn.Clock; clock.Deadline == nil || !clock.Deadline.Equal(first) || clock.Replay.Through != 4 {
		t.Fatalf("extended replay = %+v", clock)
	}
	for range 3 {
		readRecording(t, c, r)
	}
	if step, _ := c.plan(r, d.config, first); step != checkLimit {
		t.Fatal("partial replay bought more time", step)
	}
	readRecording(t, c, r)
	if step, _ := c.plan(r, d.config, time.Now()); step != readInput || !c.recording.caughtUp() {
		t.Fatal("did not settle the recovery", step)
	}
	readAnswers(t, d, r, c)
	done := checkpoint(t, i, r, 4, 2)
	if done.Checkpoint.Revision() != revision+2 {
		t.Fatal("expected one write for the final output and one for the end of the recovery")
	}
	if done.Clock.Deadline != nil || done.Clock.Replay.Through != 0 || done.Clock.Waiting == nil {
		t.Fatalf("caught up = %+v", done.Clock)
	}
	if at, _ := r.limit(d.config); !at.IsZero() {
		t.Fatalf("timed a human wait: %v", at)
	}
	// The next time nothing is missing, and the turn only waits.
	c.disconnect()
	if err := d.startRecovery(ctx, r, time.Now()); err != nil {
		t.Fatal(err)
	}
	c = openRecording(t, d, r, runner, time.Minute)
	for range 4 {
		readRecording(t, c, r)
	}
	readAnswers(t, d, r, c)
	if checkpoint(t, i, r, 4, 2).Checkpoint != done.Checkpoint {
		t.Fatal("wrote although nothing changed")
	}
}

func TestRecoveryDoesNotExtendAnAnswer(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("approval.requested", asks)
	given.Tell("approval.requested", map[string]any{"id": "2", "options": asks["options"]})
	for range 3 {
		readRecording(t, c, r)
	}
	c.disconnect()
	if _, _, err := i.store.AnswerTurnRequest(ctx, r.turn.ID, "1", turnrecord.Answer{OptionID: "once", Message: json.RawMessage(`{"messageId":"m"}`)}); err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(10 * time.Second).Truncate(time.Microsecond)
	if err := d.setRecoveryDeadline(ctx, r, &until); err != nil {
		t.Fatal(err)
	}
	given.Tell("context.update", map[string]int{"used": 30, "size": 200})
	c = openRecording(t, d, r, runner, time.Minute)
	for range 4 {
		readRecording(t, c, r)
	}
	if clock := checkpoint(t, i, r, 4, 3).Clock; clock.Deadline == nil || !clock.Deadline.Equal(until) || clock.Replay.Through != 0 || !c.recording.caughtUp() {
		t.Fatalf("recovery = %+v", clock)
	}
	// The runner is back, but has not confirmed the answer.
	readAnswers(t, d, r, c)
	checkConfirmBy(t, d, r, i.answeredAt(r.turn.ID, "1"))
	c.disconnect()
	given.Tell("approval.resolved", map[string]string{"id": "1", "outcome": "selected", "option_id": "once"})
	c = openRecording(t, d, r, runner, time.Minute)
	for range 5 {
		readRecording(t, c, r)
	}
	readAnswers(t, d, r, c)
	if at, _ := r.limit(d.config); !at.IsZero() {
		t.Fatal("still timed after the resolution", at)
	}
	if clock := checkpoint(t, i, r, 5, 5).Clock; clock.Deadline != nil || clock.Replay.Through != 0 || clock.Waiting == nil {
		t.Fatalf("after resolution = %+v", clock)
	}
}

func TestRecordReplayShorterRangeOnHandoff(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("message.delta", map[string]string{"text": "seen"})
	given.Tell("message.delta", map[string]string{"text": "lost"})
	c := openRecording(t, d, r, runner, time.Minute)
	readRecording(t, c, r)
	readRecording(t, c, r)
	c.disconnect()
	if err := i.log.Leave(ctx, r.turn.ID, r.follower.id); err != nil {
		t.Fatal(err)
	}
	d = i.driverWithLog(i.log)
	r = i.claim(d, r.turn.ID)
	status := sandbox.ExecutionStatus{Execution: r.execution(), State: sandbox.Active, Through: 2}
	if err := c.openRecord(t.Context(), d, r, runner, status, time.Minute); !refused(err, sandbox.ReplayAhead) {
		t.Fatal("accepted a shorter history", err)
	}
	failure := store.Failure{Reason: store.FailureRunner, Message: "lost history"}
	stopped, err := i.store.RequestStop(ctx, r.turn.Checkpoint, store.StopDecision{Failure: failure, Deadline: time.Now().Add(time.Minute), ControlSeq: r.follower.controlSeq})
	if err != nil {
		t.Fatal(err)
	}
	ended, err := i.store.FinishTurnRecord(ctx, r.follower.id, stopped, nil, store.Outcome{Unknown: true})
	if err != nil || !ended.RecordIncomplete || !ended.OutcomeUnknown || !checkpoint(t, i, r, 2, 2).Turn.RecordIncomplete {
		t.Fatalf("DB-only stop = %+v, %v", ended, err)
	}
}

// The first reader disconnects before seeing the advertised last event.
// Inject a different observation for the same execution after a restore.
func TestRecordReplayTerminalState(t *testing.T) {
	for _, test := range []struct {
		name        string
		first, next sandbox.ExecutionState
		through     int64
	}{
		{"finished becomes active", sandbox.Finished, sandbox.Active, 3},
		{"finished moves forward", sandbox.Finished, sandbox.Finished, 4},
		{"active ends without an event", sandbox.Active, sandbox.Finished, 3},
	} {
		for _, attempt := range []string{"reconnect", "handoff"} {
			t.Run(test.name+"/"+attempt, func(t *testing.T) {
				i, d, r, runner := recordingTurn(t)
				given := i.service.Turn(t)
				given.Tell("started", started)
				given.Tell("message.delta", map[string]string{"text": "a"})
				if test.first == sandbox.Finished {
					given.Tell("finished", finished)
				} else {
					given.Tell("message.delta", map[string]string{"text": "b"})
				}
				c := openRecording(t, d, r, runner, time.Minute)
				readRecording(t, c, r)
				readRecording(t, c, r)
				c.disconnect()
				if attempt == "handoff" {
					if err := i.log.Leave(ctx, r.turn.ID, r.follower.id); err != nil {
						t.Fatal(err)
					}
					d = i.driverWithLog(i.log)
					r = i.claim(d, r.turn.ID)
					if _, err := runner.Adopt(ctx, r.execution()); err != nil {
						t.Fatal(err)
					}
				}
				before := checkpoint(t, i, r, 2, 2)
				status := sandbox.ExecutionStatus{Execution: r.execution(), State: test.next, Through: test.through}
				err := c.openRecord(t.Context(), d, r, runner, status, time.Minute)
				if !errors.Is(err, turnrecord.ErrConflict) || c.runner != nil {
					t.Errorf("%s accepted %s(3) -> %s(%d): %v", attempt, test.first, test.next, test.through, err)
				}
				c.disconnect()
				if after := checkpoint(t, i, r, 2, 2); after.Checkpoint != before.Checkpoint || after.Turn.EndedAt != nil {
					t.Errorf("%s changed the checkpoint", attempt)
				}
				// A retry of the same terminal observation and a later terminal
				// event after a non-terminal observation are both valid.
				last := uint64(3)
				if test.first == sandbox.Active {
					given.Tell("finished", finished)
					last++
				}
				c = openRecording(t, d, r, runner, time.Minute)
				for range last {
					readRecording(t, c, r)
				}
				s := checkpoint(t, i, r, last, last-1)
				if s.Turn.State != store.TurnCompleted || s.Turn.RecordIncomplete || i.service.Activations() != 1 {
					t.Fatal("valid recovery failed")
				}
			})
		}
	}
}

// A text whose saved bytes are gone cannot go on.
func TestRecordReplayMissingLastPart(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("message.delta", map[string]string{"text": "prefix"})
	given.Tell("message.delta", map[string]string{"text": strings.Repeat("a", 64<<10)})
	for range 3 {
		readRecording(t, c, r)
	}
	checkpoint(t, i, r, 3, 3)
	c.disconnect()

	// Damage outside the save transaction.
	storetest.Exec(t, i.database, "delete from turn_bodies where owner=$1 and start_byte>0", r.turn.ID)
	c = openRecording(t, d, r, runner, time.Minute)
	for range 3 {
		if !readRecording(t, c, r).replayed {
			t.Fatal("applied an event again")
		}
	}
	given.Tell("message.delta", map[string]string{"text": strings.Repeat("b", 64<<10)})
	nextOutput(t, c)
	if _, err := d.apply(ctx, c); !errors.Is(err, turnrecord.ErrConflict) {
		t.Fatalf("went on after a gap: %v", err)
	}
	if turn, err := i.store.Turn(ctx, r.turn.ID); err != nil || turn.EndedAt != nil || turn.LastOutputSeq != 3 {
		t.Fatal("a conflict committed an outcome", err)
	}
}
