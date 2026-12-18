package driver

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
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

func checkpoint(t *testing.T, i *installation, r *run, through, output uint64) store.TurnRecord {
	t.Helper()
	snapshot, err := i.store.ReadTurnCheckpoint(ctx, r.turn.ID)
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

func applyPacket(t *testing.T, rec *turnRecorder, e sandbox.Event) recordChange {
	t.Helper()
	change, err := rec.accept(ctx, e, time.Now())
	if err != nil {
		t.Fatalf("accept %s #%d: %v", e.Name, e.Seq, err)
	}
	return change
}

func TestRecordingBoundaries(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	rec := openRecording(t, d, r, runner, time.Minute).recording
	if rec.interval != 2*time.Second {
		t.Fatal(rec.interval)
	}
	applyPacket(t, rec, packet(1, "resources.update", "{}"))
	checkpoint(t, i, r, 0, 0)
	if err := rec.flush(ctx); err != nil {
		t.Fatal(err)
	}
	checkpoint(t, i, r, 1, 0)
	applyPacket(t, rec, packet(2, "started", "{}"))
	if checkpoint(t, i, r, 2, 2).Turn.StartedAt == nil {
		t.Fatal("start missing")
	}
	applyPacket(t, rec, packet(3, "message.delta", `{"text":"a"}`))
	applyPacket(t, rec, packet(4, "message.delta", `{"text":"b"}`))
	checkpoint(t, i, r, 3, 3)
	applyPacket(t, rec, packet(5, "thought.delta", `{"text":"c"}`))
	s := checkpoint(t, i, r, 5, 5)
	if len(s.Items) != 2 || !strings.Contains(string(s.Items[0].Item), `"ab"`) || !strings.Contains(string(s.Items[1].Item), `"c"`) {
		t.Fatalf("items at new block = %+v", s.Items)
	}
	applyPacket(t, rec, packet(6, "thought.delta", `{"text":"`+strings.Repeat("x", 64<<10)+`"}`))
	checkpoint(t, i, r, 6, 6)
	applyPacket(t, rec, packet(7, "tool.call", `{"id":"t"}`))
	applyPacket(t, rec, packet(8, "tool.update", `{"id":"t","status":"in_progress"}`))
	applyPacket(t, rec, packet(9, "plan.update", `{"entries":[]}`))
	checkpoint(t, i, r, 7, 7)
	applyPacket(t, rec, packet(10, "tool.update", `{"id":"t","status":"failed"}`))
	if len(checkpoint(t, i, r, 10, 10).Items) != 4 {
		t.Fatal("missing plan or tool")
	}
	for j := uint64(1); j <= checkpointEvents; j++ {
		applyPacket(t, rec, packet(10+j, "resources.update", "{}"))
	}
	checkpoint(t, i, r, 10+checkpointEvents, 10)
}

func TestRecordingSilence(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, 400*time.Millisecond)
	rec := c.recording
	first := time.Now()
	for j := range 2 {
		if _, err := rec.accept(ctx, packet(uint64(j+1), "plan.update", `{"entries":[]}`), first.Add(time.Duration(j)*time.Millisecond)); err != nil {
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
	if err := rec.flush(ctx); err != nil {
		t.Fatal(err)
	}
	saved := checkpoint(t, i, r, 2, 2).Checkpoint
	if err := rec.flush(ctx); err != nil {
		t.Fatal(err)
	}
	if !rec.flushAt.IsZero() || checkpoint(t, i, r, 2, 2).Checkpoint != saved {
		t.Fatal("idle checkpoint changed")
	}
}

func TestRecordingAnswerRace(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	rec := openRecording(t, d, r, runner, time.Minute).recording
	applyPacket(t, rec, packet(1, "started", "{}"))
	applyPacket(t, rec, packet(2, "approval.requested", `{"id":"1","options":[{"id":"once"}]}`))
	if checkpoint(t, i, r, 2, 2).Turn.WaitingSince == nil {
		t.Fatal("question not waiting")
	}
	applyPacket(t, rec, packet(3, "plan.update", `{"entries":[]}`))
	answer := turnrecord.Answer{OptionID: "once", Message: json.RawMessage(`{"messageId":"m"}`), By: &turnrecord.Person{Issuer: "issuer", Subject: "ada"}}
	if _, _, err := i.store.AnswerTurnRequest(ctx, r.turn.ID, "1", answer); err != nil {
		t.Fatal(err)
	}
	applyPacket(t, rec, packet(4, "approval.resolved", `{"id":"1","outcome":"selected","option_id":"once"}`))
	s := checkpoint(t, i, r, 4, 4)
	if s.Turn.WaitingSince != nil || len(s.Requests) != 1 || !s.Requests[0].Resolved || s.Requests[0].AnswerMessageID != "m" || len(s.Items) != 2 || !strings.Contains(string(s.Items[0].Item), `"ada"`) {
		t.Fatalf("request = %+v, items = %+v", s.Requests, s.Items)
	}
}

func TestRecordingLostWriter(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	rec := openRecording(t, d, r, runner, time.Minute).recording
	applyPacket(t, rec, packet(1, "started", "{}"))
	applyPacket(t, rec, packet(2, "plan.update", "{}"))
	claimed, err := i.store.ClaimTurnWriter(ctx, rec.saved, uuid.New())
	if err != nil {
		t.Fatal(err)
	}
	if err := rec.flush(ctx); !errors.Is(err, store.ErrChanged) {
		t.Fatal(err)
	}
	if _, err := rec.accept(ctx, packet(3, "finished", `{"stop_reason":"end_turn"}`), time.Now()); !errors.Is(err, store.ErrChanged) {
		t.Fatal(err)
	}
	if s := checkpoint(t, i, r, 1, 1); s.Checkpoint != claimed || len(s.Items) != 0 || s.Turn.EndedAt != nil {
		t.Fatal("old writer advanced")
	}
}

func TestRecordingForcedStop(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	rec := openRecording(t, d, r, runner, time.Minute).recording
	applyPacket(t, rec, packet(1, "started", "{}"))
	applyPacket(t, rec, packet(2, "plan.update", "{}"))
	failure := store.Failure{Reason: store.FailureTimedOut, Message: "expired"}
	if _, err := i.store.RequestStop(ctx, rec.saved, store.StopDecision{Failure: failure, Deadline: time.Now().Add(time.Minute), ControlSeq: r.follower.controlSeq}); err != nil {
		t.Fatal(err)
	}
	end, err := rec.finish(ctx, store.Outcome{Unknown: true, Incomplete: true})
	if err != nil {
		t.Fatal(err)
	}
	if !end.OutcomeUnknown || !end.RecordIncomplete || len(checkpoint(t, i, r, 2, 2).Items) != 1 {
		t.Fatal("lost final changes or warnings")
	}
}

func TestRecordingConflictingAnswer(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	rec := openRecording(t, d, r, runner, time.Minute).recording
	applyPacket(t, rec, packet(1, "started", "{}"))
	applyPacket(t, rec, packet(2, "approval.requested", `{"id":"1","options":[{"id":"once"},{"id":"always"}]}`))
	answer := turnrecord.Answer{OptionID: "once", Message: json.RawMessage(`{"messageId":"m"}`)}
	if _, _, err := i.store.AnswerTurnRequest(ctx, r.turn.ID, "1", answer); err != nil {
		t.Fatal(err)
	}
	before := checkpoint(t, i, r, 2, 2)
	wrong := packet(3, "approval.resolved", `{"id":"1","outcome":"selected","option_id":"always"}`)
	if _, err := rec.accept(ctx, wrong, time.Now()); !errors.Is(err, turnrecord.ErrConflict) {
		t.Fatal(err)
	}
	after := checkpoint(t, i, r, 2, 2)
	if after.Checkpoint != before.Checkpoint || !after.Requests[0].Pending() {
		t.Fatal("overwrote accepted answer")
	}
}
