package driver

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
	"aviary/supervisor/internal/turnrecord"
)

func nextOutput(t *testing.T, c *connection) {
	t.Helper()
	if c.next.Seq == 0 && len(c.outputs) == 0 {
		timer := time.NewTimer(time.Hour)
		defer timer.Stop()
		if err := c.wait(t.Context(), c.recording.owner.follower, timer, time.Now().Add(3*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
}

func applyNext(t *testing.T, d *Driver, c *connection) {
	t.Helper()
	nextOutput(t, c)
	if ended, err := d.apply(ctx, c); err != nil || ended != nil {
		t.Fatalf("apply: %v, %v", ended, err)
	}
}

func TestToolBatchCheckpoint(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	given := i.service.Turn(t)
	given.Tell("started", started)
	applyNext(t, d, c)
	before := checkpoint(t, i, r, 1, 1).Checkpoint
	given.Tell("resources.update", map[string]int{"used": 1})
	applyNext(t, d, c)
	given.Tell("tool.call", map[string]string{"id": "a", "title": "first"})
	given.Tell("tool.call", map[string]string{"id": "b"})
	given.Tell("tool.update", map[string]string{"id": "a", "status": "in_progress"})
	given.Tell("tool.update", map[string]string{"id": "b", "status": "failed"})
	given.Tell("tool.update", map[string]string{"id": "a", "status": "completed"})
	given.Tell("approval.requested", asks)
	i.eventually("five tool events queued", func() bool { return len(c.stream.events) == 5 })
	applyNext(t, d, c)
	after := checkpoint(t, i, r, 7, 7)
	if after.Checkpoint.Revision() != before.Revision()+1 || len(after.Requests) != 0 {
		t.Fatal("tool changes did not share one checkpoint before the question")
	}
	if got := i.items(r.turn.ID); got != `[{"id":"a","status":"completed","title":"first","type":"tool_call"},{"id":"b","status":"failed","type":"tool_call"}]` {
		t.Fatal(got)
	}
	if tail, err := d.events.Tail(ctx, r.turn.ID); err != nil || tail != events.OutputID(3) {
		t.Fatal(tail, err)
	}
	now := time.Now()
	r.turn.Clock.Cancelled = &now
	if step, _ := c.plan(r, d.config, now); step != cancelExecution {
		t.Fatal("pending publications delayed cancellation")
	}
	r.turn.Clock.Cancelled = nil
	for range 4 {
		applyNext(t, d, c)
	}
	batch, err := d.events.Read(ctx, r.turn.ID, events.OutputID(1), 0)
	if err != nil || len(batch) != 5 {
		t.Fatal(batch, err)
	}
	prev := uint64(1)
	for j, e := range batch {
		seq, err := e.SequenceAfter(prev)
		if err != nil || seq != uint64(j+3) {
			t.Fatal(e, err)
		}
		prev = seq
	}
	if !strings.Contains(batch[2].Data, "in_progress") || checkpoint(t, i, r, 7, 7).Checkpoint != after.Checkpoint {
		t.Fatal("lost an intermediate update or rewrote the batch")
	}
	applyNext(t, d, c)
	if s := checkpoint(t, i, r, 8, 8); len(s.Requests) != 1 || s.Clock.Waiting == nil {
		t.Fatal("missing question")
	}
}

func TestToolBatchByteLimit(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	given := i.service.Turn(t)
	given.Tell("started", started)
	given.Tell("message.delta", map[string]string{"text": "begin"})
	given.Tell("message.delta", map[string]string{"text": strings.Repeat("x", checkpointBytes-1024)})
	for range 3 {
		applyNext(t, d, c)
	}
	given.Tell("tool.call", map[string]string{"id": "a"})
	given.Tell("tool.update", map[string]string{"id": "a", "status": "completed", "output": strings.Repeat("x", 2048)})
	i.eventually("both tools queued", func() bool { return len(c.stream.events) == 2 })
	applyNext(t, d, c)
	checkpoint(t, i, r, 4, 4)
	if c.next.Seq != 5 {
		t.Fatal("lost the event that did not fit")
	}
	applyNext(t, d, c)
	checkpoint(t, i, r, 5, 5)
	if c.next.Seq != 0 {
		t.Fatal("retained the consumed update")
	}
}

func TestToolBatchStreamOrder(t *testing.T) {
	i, d, r, _ := recordingTurn(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "id: 1\nevent: started\ndata: {}\n\n")
		fmt.Fprint(w, "id: 2\nevent: tool.call\ndata: {\"id\":\"a\"}\n\n")
		fmt.Fprintf(w, "id: 3\nevent: tool.update\ndata: {\"id\":\"a\",\"status\":\"completed\",\"output\":%q}\n\n", strings.Repeat("x", checkpointBytes))
		const prefix = `{"id":"b","title":"`
		const suffix = `"}`
		padding := strings.Repeat("y", checkpointBytes-len("tool.call")-len(prefix)-len(suffix))
		fmt.Fprintf(w, "id: 4\nevent: tool.call\ndata: %s%s%s\n\n", prefix, padding, suffix)
		fmt.Fprint(w, "id: 5\nevent: tool.call\ndata: {\"id\":\"c\"}\n\n")
	}))
	defer server.Close()
	var c connection
	status := sandbox.ExecutionStatus{Execution: r.execution(), State: sandbox.Active}
	if err := c.openRecord(t.Context(), d, r, sandbox.RunnerAt(server.URL), status, time.Minute); err != nil {
		t.Fatal(err)
	}
	defer c.disconnect()
	for seq := uint64(1); seq <= 5; seq++ {
		applyNext(t, d, &c)
		checkpoint(t, i, r, seq, seq)
	}
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	if err := c.wait(t.Context(), r.follower, timer, time.Now().Add(time.Second)); !errors.Is(err, errDisconnected) {
		t.Fatal("expected EOF after the last tool", err)
	}
}

func TestToolBatchHandoff(t *testing.T) {
	t.Run("after save", func(t *testing.T) { toolBatchHandoff(t, false) })
	t.Run("after first publication", func(t *testing.T) { toolBatchHandoff(t, true) })
}

func toolBatchHandoff(t *testing.T, publish bool) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	given := i.service.Turn(t)
	given.Tell("started", started)
	applyNext(t, d, c)
	for j := range toolBatchSize + 1 {
		given.Tell("tool.call", map[string]string{"id": fmt.Sprint(j)})
	}
	i.eventually("full tool window", func() bool { return len(c.stream.events) == toolBatchSize })
	last := events.OutputID(1)
	if publish {
		applyNext(t, d, c)
		last = events.OutputID(2)
	} else if change := readRecording(t, c, r); change.output == nil || change.output.Seq != 2 {
		t.Fatal("missing first output after save")
	}
	if tail, err := d.events.Tail(ctx, r.turn.ID); err != nil || tail != last {
		t.Fatal(tail, err)
	}
	const through = toolBatchSize + 1
	saved := checkpoint(t, i, r, through, through)
	if len(saved.Items) != toolBatchSize || len(c.outputs) != toolBatchSize-1 {
		t.Fatal(len(saved.Items), len(c.outputs))
	}
	now := time.Now()
	r.turn.Clock.Cancelled = &now
	if step, _ := c.plan(r, d.config, now); step != cancelExecution {
		t.Fatal("queued batch delayed stop")
	}
	r.turn.Clock.Cancelled = nil
	deadline, _ := r.limit(d.config)
	if step, _ := c.plan(r, d.config, deadline); step != checkLimit {
		t.Fatal("queued batch delayed deadline")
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
	given.Tell("tool.update", map[string]string{"id": "0", "status": "completed"})
	for range through {
		if !readRecording(t, c, owner).replayed {
			t.Fatal("reapplied a committed tool")
		}
	}
	i.eventually("tools on both sides of the replay target", func() bool { return len(c.stream.events) == 2 })
	applyNext(t, next, c)
	s := checkpoint(t, i, owner, through+1, through+1)
	if len(s.Items) != toolBatchSize+1 || s.Clock.Replay.Through != 0 {
		t.Fatal("crossed the replay boundary")
	}
	batch, err := next.events.Read(ctx, r.turn.ID, last, 0)
	if err != nil || len(batch) != 1 || batch[0].Prev != fmt.Sprint(through) {
		t.Fatal(batch, err)
	}
	applyNext(t, next, c)
	s = checkpoint(t, i, owner, through+2, through+2)
	status, err := runner.Inspect(ctx, owner.execution())
	if err != nil || status.Generation.Bytes != s.Checkpoint.GeneratedBytes {
		t.Fatalf("generated bytes after tool batch replay: %+v, %+v, %v", status, s.Checkpoint, err)
	}
	if !strings.Contains(string(s.Items[0].Item), "completed") || len(s.Items) != toolBatchSize+1 {
		t.Fatal("failed to edit the recovered item")
	}
}

func TestToolBatchRace(t *testing.T) {
	for _, race := range []string{"answer", "writer", "save failed", "invalid update"} {
		t.Run(race, func(t *testing.T) {
			i, d, r, runner := recordingTurn(t)
			c := openRecording(t, d, r, runner, time.Minute)
			given := i.service.Turn(t)
			given.Tell("started", started)
			given.Tell("approval.requested", asks)
			applyNext(t, d, c)
			applyNext(t, d, c)
			before := checkpoint(t, i, r, 2, 2).Checkpoint
			given.Tell("tool.call", map[string]string{"id": "a"})
			given.Tell("tool.update", map[string]string{"id": "a", "status": "completed"})
			count := 2
			switch race {
			case "answer":
				acceptOption(t, i, r, "1")
			case "writer":
				if _, err := i.store.ClaimTurnWriter(ctx, before, uuid.New()); err != nil {
					t.Fatal(err)
				}
			case "save failed":
				storetest.Exec(t, i.database, "alter table turn_items add constraint reject_batch check (seq < 2)")
			case "invalid update":
				count++
				given.Tell("tool.update", map[string]string{"status": "failed"})
			}
			i.eventually("tools queued", func() bool { return len(c.stream.events) == count })
			if race == "writer" || race == "save failed" {
				nextOutput(t, c)
				_, err := d.apply(ctx, c)
				tail, readErr := d.events.Tail(ctx, r.turn.ID)
				if readErr != nil || tail != events.OutputID(2) {
					t.Fatal(tail, readErr)
				}
				if err == nil || len(c.outputs) != 0 || len(checkpoint(t, i, r, 2, 2).Items) != 1 {
					t.Fatal("failed batch saved or published tools", err)
				}
				if race == "writer" {
					if !errors.Is(err, store.ErrChanged) {
						t.Fatal(err)
					}
					return
				}
				if !strings.Contains(err.Error(), "reject_batch") || checkpoint(t, i, r, 2, 2).Checkpoint != before {
					t.Fatal("expected rollback", err)
				}
				c.disconnect()
				storetest.Exec(t, i.database, "alter table turn_items drop constraint reject_batch")
				c = openRecording(t, d, r, runner, time.Minute)
				for range 2 {
					if !readRecording(t, c, r).replayed {
						t.Fatal("reapplied the prefix")
					}
				}
			}
			applyNext(t, d, c)
			applyNext(t, d, c)
			s := checkpoint(t, i, r, 4, 4)
			if len(s.Items) != 2 || !strings.Contains(string(s.Items[1].Item), "completed") {
				t.Fatal("lost valid tool events")
			}
			if race == "answer" {
				if !s.Requests[0].Pending() || !strings.Contains(string(s.Items[0].Item), "answer-1") || s.Checkpoint.Revision() != before.Revision()+2 {
					t.Fatal("lost answer or repeated the checkpoint")
				}
			} else if race == "invalid update" {
				if _, err := d.apply(ctx, c); !errors.Is(err, turnrecord.ErrConflict) || checkpoint(t, i, r, 4, 4).Checkpoint != s.Checkpoint {
					t.Fatal("invalid update advanced the record", err)
				}
			}
		})
	}
}

func TestToolBatchMixedBoundaries(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	given := i.service.Turn(t)
	sequence := []struct {
		name string
		data any
	}{
		{"started", started},
		{"tool.call", map[string]string{"id": "a"}},
		{"message.delta", map[string]string{"text": "answer"}},
		{"tool.call", map[string]string{"id": "b"}},
		{"approval.requested", asks},
		{"tool.update", map[string]string{"id": "a", "status": "completed"}},
		{"surface.update", map[string]any{"id": "form", "message": map[string]string{"name": "email"}}},
		{"surface.waiting", map[string]string{"id": "form", "request": "2"}},
		{"tool.update", map[string]string{"id": "b", "status": "failed"}},
		{"surface.cancelled", map[string]string{"id": "form", "request": "2"}},
		{"approval.resolved", map[string]string{"id": "1", "outcome": "cancelled"}},
		{"finished", finished},
	}
	for _, e := range sequence {
		given.Tell(e.name, e.data)
	}
	last := uint64(len(sequence) - 1)
	for j, e := range sequence[:last] {
		applyNext(t, d, c)
		seq := uint64(j + 1)
		want := seq
		if e.name == "surface.update" {
			want--
		}
		checkpoint(t, i, r, want, want)
		if c.recording.current.through != seq {
			t.Fatalf("crossed %s at %d", e.name, seq)
		}
	}
	nextOutput(t, c)
	turn, err := d.apply(ctx, c)
	if err != nil || turn == nil || turn.State != store.TurnCompleted || turn.RecordIncomplete {
		t.Fatal(turn, err)
	}
	checkpoint(t, i, r, last+1, last)
	batch, err := d.events.Read(ctx, r.turn.ID, events.Start, 0)
	if err != nil || len(batch) != int(last) {
		t.Fatal(len(batch), err)
	}
	for j, e := range batch {
		want := sequence[j].name
		if j == 0 {
			want = events.TurnStarted
		}
		if seq, err := e.SequenceAfter(uint64(j)); err != nil || seq != uint64(j+1) || e.Type != want {
			t.Fatalf("event %d: %+v, want %s", j+1, e, want)
		}
	}
}

func TestToolPreviewCommit(t *testing.T) {
	for _, test := range []string{"answer", "writer", "save failed"} {
		t.Run(test, func(t *testing.T) {
			i, d, r, runner := recordingTurn(t)
			c := openRecording(t, d, r, runner, time.Minute)
			given := i.service.Turn(t)
			given.Tell("started", started)
			given.Tell("approval.requested", asks)
			applyNext(t, d, c)
			applyNext(t, d, c)
			before := checkpoint(t, i, r, 2, 2).Checkpoint
			body := strings.Repeat("abc", 30000)
			given.Tell("tool.update", map[string]string{"id": "read", "status": "in_progress", "output": body})
			nextOutput(t, c)
			switch test {
			case "answer":
				acceptOption(t, i, r, "1")
			case "writer":
				if _, err := i.store.ClaimTurnWriter(ctx, before, uuid.New()); err != nil {
					t.Fatal(err)
				}
			case "save failed":
				storetest.Exec(t, i.database, "alter table turn_items add constraint reject_preview check (seq < 2)")
			}
			_, err := d.apply(ctx, c)
			batch, readErr := d.events.Read(ctx, r.turn.ID, events.OutputID(2), 0)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if test != "answer" {
				if err == nil || len(batch) != 0 || len(checkpoint(t, i, r, 2, 2).Items) != 1 {
					t.Fatal("published before commit", len(batch), err)
				}
				return
			}
			if err != nil || len(batch) != 1 || batch[0].Type != events.ToolPreview || len(batch[0].Data) > 2048 {
				t.Fatal("missing compact patch", err)
			}
			seq, err := batch[0].SequenceAfter(2)
			var patch struct{ Excerpts []v1.Excerpt }
			if err != nil || seq != 3 || json.Unmarshal([]byte(batch[0].Data), &patch) != nil || len(patch.Excerpts) != 1 {
				t.Fatal("invalid patch", err)
			}
			ref := patch.Excerpts[0]
			saved := checkpoint(t, i, r, 3, 3)
			if !saved.Requests[0].Pending() || ref.Item != 2 || ref.Generation != saved.Checkpoint.Revision() {
				t.Fatal("stale source after rebase", ref)
			}
			got, err := i.store.ReadSource(ctx, ref.Source, 0, ref.End)
			if err != nil || string(got) != body {
				t.Fatal("unreadable committed source", err)
			}
		})
	}
}

func TestToolPreviewBatch(t *testing.T) {
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	given := i.service.Turn(t)
	given.Tell("started", started)
	applyNext(t, d, c)
	before := checkpoint(t, i, r, 1, 1).Checkpoint
	given.Tell("tool.call", map[string]string{"id": "short"})
	for _, id := range []string{"a", "b"} {
		given.Tell("tool.call", map[string]string{"id": id, "output": strings.Repeat(id, 9000)})
	}
	given.Tell("tool.update", map[string]string{"id": "short", "status": "completed"})
	given.Tell("tool.update", map[string]string{"id": "a", "output": "small", "status": "completed"})
	i.eventually("tools queued", func() bool { return len(c.stream.events) == 5 })
	applyNext(t, d, c)
	saved := checkpoint(t, i, r, 5, 5)
	if saved.Checkpoint.Revision() != before.Revision()+1 || c.next.Seq != 6 {
		t.Fatal("lost the shared checkpoint or crossed a replacement")
	}
	for range 3 {
		applyNext(t, d, c)
	}
	batch, err := d.events.Read(ctx, r.turn.ID, events.OutputID(1), 0)
	if err != nil || len(batch) != 4 {
		t.Fatal("missing tools", err)
	}
	for j, e := range batch {
		seq, err := e.SequenceAfter(uint64(j + 1))
		if err != nil || seq != uint64(j+2) {
			t.Fatal("sequence", seq, err)
		}
		if j == 0 || j == 3 {
			if e.Type == events.ToolPreview || !strings.Contains(e.Data, "short") {
				t.Fatal("lost inline event")
			}
			continue
		}
		var patch struct{ Excerpts []v1.Excerpt }
		if e.Type != events.ToolPreview || json.Unmarshal([]byte(e.Data), &patch) != nil || len(patch.Excerpts) != 1 {
			t.Fatal("missing reference")
		}
		ref := patch.Excerpts[0]
		body, err := i.store.ReadSource(ctx, ref.Source, 0, ref.End)
		if err != nil || ref.Item != j+1 || string(body) != strings.Repeat([]string{"a", "b"}[j-1], 9000) {
			t.Fatal("wrong source", ref, err)
		}
	}
	applyNext(t, d, c)
	if got := checkpoint(t, i, r, 6, 6); got.Checkpoint.Revision() != before.Revision()+2 || !strings.Contains(string(got.Items[1].Item), "small") {
		t.Fatal("lost replacement")
	}
}
