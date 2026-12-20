package driver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
	"aviary/supervisor/internal/turnrecord"
)

func recordingTurn(t *testing.T) (*installation, *Driver, *run, *sandbox.Runner) {
	t.Helper()
	i := install(t, func(c *Config) { c.Sweep = time.Minute })
	d, r := i.follow(i.log)
	runner := d.sandboxes.Runner(r.turn.Sandbox)
	if _, err := runner.Activate(ctx, r.execution()); err != nil {
		t.Fatal(err)
	}
	return i, d, r, runner
}

func openRecording(t *testing.T, d *Driver, r *run, runner *sandbox.Runner, ttl time.Duration) *connection {
	t.Helper()
	status, err := runner.Inspect(ctx, r.execution())
	if err != nil {
		t.Fatal(err)
	}
	c := &connection{}
	if err := c.openRecord(t.Context(), d, r, runner, status, ttl); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.disconnect)
	return c
}

func checkpoint(t *testing.T, i *installation, r *run, through, output uint64) storetest.Record {
	t.Helper()
	snapshot, err := storetest.ReadRecord(ctx, i.store, r.turn.ID)
	if err != nil {
		t.Fatal(err)
	}
	cp := snapshot.Checkpoint
	if cp.RecordedSeq != through || cp.LastOutputSeq != output || (cp.Digest == [32]byte{}) != (through == 0) {
		t.Fatalf("checkpoint = %+v, want positions %d/%d", cp, through, output)
	}
	return snapshot
}

func packet(seq uint64, kind, data string) sandbox.Event {
	return sandbox.Event{Seq: seq, Name: kind, Data: json.RawMessage(data)}
}

func applyPacket(t *testing.T, c *connection, e sandbox.Event) recordChange {
	t.Helper()
	change, err := c.accept(ctx, e, time.Now())
	if err != nil {
		t.Fatalf("accept %s #%d: %v", e.Name, e.Seq, err)
	}
	return change
}

func TestRecordingBoundaries(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	if c.recording.interval != 2*time.Second {
		t.Fatal(c.recording.interval)
	}
	applyPacket(t, c, packet(1, "resources.update", "{}"))
	checkpoint(t, i, r, 0, 0)
	if err := c.recording.flush(ctx); err != nil {
		t.Fatal(err)
	}
	checkpoint(t, i, r, 1, 0)
	applyPacket(t, c, packet(2, "started", "{}"))
	if checkpoint(t, i, r, 2, 2).Turn.StartedAt == nil {
		t.Fatal("start missing")
	}
	applyPacket(t, c, packet(3, "message.delta", `{"text":"a"}`))
	applyPacket(t, c, packet(4, "message.delta", `{"text":"b"}`))
	checkpoint(t, i, r, 3, 3)
	applyPacket(t, c, packet(5, "thought.delta", `{"text":"c"}`))
	s := checkpoint(t, i, r, 5, 5)
	if len(s.Items) != 2 || !strings.Contains(string(s.Items[0].Item), `"ab"`) || !strings.Contains(string(s.Items[1].Item), `"c"`) {
		t.Fatalf("items at new block = %+v", s.Items)
	}
	applyPacket(t, c, packet(6, "thought.delta", `{"text":"`+strings.Repeat("x", 64<<10)+`"}`))
	checkpoint(t, i, r, 6, 6)
	applyPacket(t, c, packet(7, "tool.call", `{"id":"t"}`))
	applyPacket(t, c, packet(8, "tool.update", `{"id":"t","status":"in_progress"}`))
	applyPacket(t, c, packet(9, "plan.update", `{"entries":[]}`))
	checkpoint(t, i, r, 7, 7)
	applyPacket(t, c, packet(10, "tool.update", `{"id":"t","status":"failed"}`))
	if len(checkpoint(t, i, r, 10, 10).Items) != 4 {
		t.Fatal("missing plan or tool")
	}
	for j := uint64(1); j <= checkpointEvents; j++ {
		applyPacket(t, c, packet(10+j, "resources.update", "{}"))
	}
	checkpoint(t, i, r, 10+checkpointEvents, 10)
}

func TestRecordingSurfaceWait(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	applyPacket(t, c, packet(1, "started", "{}"))
	message := `{"text":"` + strings.Repeat("a", checkpointBytes) + `"}`
	applyPacket(t, c, packet(2, "surface.update", `{"id":"form","message":`+message+`}`))
	first := checkpoint(t, i, r, 2, 2)
	want := "[" + message + "]"
	ref := v1.Source{TurnID: r.turn.ID.String(), Item: 1, Field: "messages", Generation: first.Checkpoint.Revision(), End: int64(len(want))}
	checkSource := func() {
		t.Helper()
		data, err := i.store.ReadSource(ctx, ref, 0, ref.End)
		if err != nil || string(data) != want {
			t.Fatalf("original surface generation %d: got %d bytes, %v", ref.Generation, len(data), err)
		}
	}
	checkSource()
	storetest.Exec(t, i.database, `alter table turn_segments add constraint no_rewrite check (field <> 'messages') not valid`)
	applyPacket(t, c, packet(3, "surface.waiting", `{"id":"form","request":"1"}`))
	saved := checkpoint(t, i, r, 3, 3)
	if saved.Turn.WaitingSince == nil || len(saved.Items) != 1 || !strings.Contains(string(saved.Items[0].Item), `"asked":true`) ||
		len(saved.Requests) != 1 || saved.Requests[0].Surface != "form" || saved.Requests[0].ID != "1" || !saved.Requests[0].Waiting() {
		t.Fatal("missing surface wait after restore")
	}
	checkSource()
}

func TestRecordingSilence(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, 400*time.Millisecond)
	first := time.Now()
	for j := range 2 {
		if _, err := c.accept(ctx, packet(uint64(j+1), "plan.update", `{"entries":[]}`), first.Add(time.Duration(j)*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
	}
	want := first.Add(100 * time.Millisecond)
	step, wake := c.plan(r, d.config, want.Add(-1))
	if step != waitForInput || !wake.Equal(want) {
		t.Fatalf("wake = %v, %v, want %v", step, wake, want)
	}
	timeout, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	if err := c.wait(timeout, r.follower, timer, wake); err != nil {
		t.Fatal(err)
	}
	if step, _ := c.plan(r, d.config, time.Now()); step != flushRecord {
		t.Fatalf("silent runner: %v", step)
	}
	c.next = packet(3, "resources.update", "{}")
	if step, _ := c.plan(r, d.config, want); step != flushRecord {
		t.Fatalf("busy runner: %v", step)
	}
	if err := c.recording.flush(ctx); err != nil {
		t.Fatal(err)
	}
	saved := checkpoint(t, i, r, 2, 2).Checkpoint
	if err := c.recording.flush(ctx); err != nil {
		t.Fatal(err)
	}
	if !c.recording.flushAt.IsZero() || checkpoint(t, i, r, 2, 2).Checkpoint != saved {
		t.Fatal("idle checkpoint changed")
	}
}

func TestRecordingAnswerRace(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	applyPacket(t, c, packet(1, "started", "{}"))
	applyPacket(t, c, packet(2, "approval.requested", `{"id":"1","options":[{"id":"once"}]}`))
	if checkpoint(t, i, r, 2, 2).Turn.WaitingSince == nil {
		t.Fatal("question not waiting")
	}
	applyPacket(t, c, packet(3, "message.delta", `{"text":"a"}`))
	middle := strings.Repeat("가", 24<<10)
	applyPacket(t, c, packet(4, "message.delta", `{"text":"`+middle+`"}`))
	applyPacket(t, c, packet(5, "message.delta", `{"text":"b"}`))
	applyPacket(t, c, packet(6, "plan.update", `{"entries":[]}`))
	answer := turnrecord.Answer{OptionID: "once", Message: json.RawMessage(`{"messageId":"m"}`), By: &turnrecord.Person{Issuer: "issuer", Subject: "ada"}}
	if _, _, err := i.store.AnswerTurnRequest(ctx, r.turn.ID, "1", answer); err != nil {
		t.Fatal(err)
	}
	applyPacket(t, c, packet(7, "approval.resolved", `{"id":"1","outcome":"selected","option_id":"once"}`))
	s := checkpoint(t, i, r, 7, 7)
	if len(s.Items) != 3 || string(s.Items[1].Item) != `{"type":"message","text":"a`+middle+`b"}` {
		t.Fatalf("rebased continuation = %+v", s.Items)
	}
	if s.Turn.WaitingSince != nil || len(s.Requests) != 1 || !s.Requests[0].Resolved || s.Requests[0].AnswerMessageID != "m" || !strings.Contains(string(s.Items[0].Item), `"ada"`) {
		t.Fatalf("request = %+v, items = %+v", s.Requests, s.Items)
	}
}

func TestRecordingMergesAnswersDuringFlush(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	applyPacket(t, c, packet(1, "started", "{}"))
	applyPacket(t, c, packet(2, "approval.requested", `{"id":"1","options":[{"id":"once"}]}`))
	applyPacket(t, c, packet(3, "surface.update", `{"id":"form","message":{}}`))
	applyPacket(t, c, packet(4, "surface.waiting", `{"id":"form","request":"2"}`))
	readAnswers(t, d, r, c)
	applyPacket(t, c, packet(5, "message.delta", `{"text":"안"}`))
	applyPacket(t, c, packet(6, "message.delta", `{"text":"녕"}`))
	record := c.recording.current.record
	acceptOption(t, i, r, "1")
	i.answer(r.turn.ID, "2", json.RawMessage(`{"text":"yes"}`))
	if err := c.flush(ctx); err != nil {
		t.Fatal(err)
	}
	if record != c.recording.current.record || r.turn.Clock.Waiting != nil {
		t.Fatal("rebuilt the turn or kept waiting for answered requests")
	}
	if step, _ := c.plan(r, d.config, time.Now()); step != readInput {
		t.Fatalf("answers not scheduled for delivery: %v", step)
	}
	applyPacket(t, c, packet(7, "approval.resolved", `{"id":"1","outcome":"selected","option_id":"once"}`))
	applyPacket(t, c, packet(8, "surface.answered", `{"id":"form","request":"2","text":"yes"}`))
	s := checkpoint(t, i, r, 8, 8)
	if len(s.Items) != 4 || !strings.Contains(string(s.Items[0].Item), "answer-1") ||
		!strings.Contains(string(s.Items[2].Item), "안녕") || !strings.Contains(string(s.Items[3].Item), "messageId") ||
		!s.Requests[0].Resolved || !s.Requests[1].Resolved {
		t.Fatalf("lost a continuation or an answer: %+v", s)
	}
}

func TestRecordingRejectsUnexplainedRevision(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	applyPacket(t, c, packet(1, "started", "{}"))
	applyPacket(t, c, packet(2, "approval.requested", `{"id":"1","options":[{"id":"once"}]}`))
	applyPacket(t, c, packet(3, "resources.update", "{}"))
	until := time.Now().Add(time.Minute)
	if _, err := i.store.SetRecoveryDeadline(ctx, c.recording.saved, &until); err != nil {
		t.Fatal(err)
	}
	acceptOption(t, i, r, "1")
	if err := c.flush(ctx); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("accepted a revision not accounted for by answers: %v", err)
	}
	checkpoint(t, i, r, 2, 2)
}

func TestRecordingLostWriter(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	applyPacket(t, c, packet(1, "started", "{}"))
	applyPacket(t, c, packet(2, "plan.update", "{}"))
	claimed, err := i.store.ClaimTurnWriter(ctx, c.recording.saved, uuid.New())
	if err != nil {
		t.Fatal(err)
	}
	if err := c.recording.flush(ctx); !errors.Is(err, store.ErrChanged) {
		t.Fatal(err)
	}
	if _, err := c.accept(ctx, packet(3, "finished", `{"stop_reason":"end_turn"}`), time.Now()); !errors.Is(err, store.ErrChanged) {
		t.Fatal(err)
	}
	if s := checkpoint(t, i, r, 1, 1); s.Checkpoint != claimed || len(s.Items) != 0 || s.Turn.EndedAt != nil {
		t.Fatal("old writer advanced")
	}
}

func TestRecordingFinishRacesCancellation(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	applyPacket(t, c, packet(1, "started", "{}"))
	applyPacket(t, c, packet(2, "plan.update", "{}"))
	checkpoint(t, i, r, 1, 1)
	i.cancel(r.turn.ID, false)
	change := applyPacket(t, c, packet(3, "finished", `{"stop_reason":"cancelled","context":{"used":12}}`))
	if change.ended == nil || change.ended.State != store.TurnCancelled || string(change.report) != `{"used":12}` {
		t.Fatalf("rebased finish = %+v", change)
	}
	saved := checkpoint(t, i, r, 3, 2)
	if saved.Turn.OutcomeUnknown || saved.Turn.RecordIncomplete || len(saved.Items) != 1 {
		t.Fatalf("confirmed cancellation = %+v", saved)
	}
}

func TestRecordingConflictingAnswer(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	applyPacket(t, c, packet(1, "started", "{}"))
	applyPacket(t, c, packet(2, "approval.requested", `{"id":"1","options":[{"id":"once"},{"id":"always"}]}`))
	answer := turnrecord.Answer{OptionID: "once", Message: json.RawMessage(`{"messageId":"m"}`)}
	if _, _, err := i.store.AnswerTurnRequest(ctx, r.turn.ID, "1", answer); err != nil {
		t.Fatal(err)
	}
	before := checkpoint(t, i, r, 2, 2)
	wrong := packet(3, "approval.resolved", `{"id":"1","outcome":"selected","option_id":"always"}`)
	if _, err := c.accept(ctx, wrong, time.Now()); !errors.Is(err, turnrecord.ErrConflict) {
		t.Fatal(err)
	}
	after := checkpoint(t, i, r, 2, 2)
	if after.Checkpoint != before.Checkpoint || !after.Requests[0].Pending() {
		t.Fatal("overwrote accepted answer")
	}
}
