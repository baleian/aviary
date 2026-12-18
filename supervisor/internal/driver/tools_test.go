package driver

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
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
	i.eventually("five tool events queued", func() bool { return len(c.stream.tools) == 5 })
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
	given.Tell("message.delta", map[string]string{"text": strings.Repeat("x", checkpointBytes/2)})
	for range 3 {
		applyNext(t, d, c)
	}
	given.Tell("tool.call", map[string]string{"id": "a"})
	given.Tell("tool.update", map[string]string{"id": "a", "status": "completed", "output": strings.Repeat("x", checkpointBytes/2)})
	i.eventually("both tools queued", func() bool { return len(c.stream.tools) == 2 })
	applyNext(t, d, c)
	checkpoint(t, i, r, 4, 4)
	applyNext(t, d, c)
	checkpoint(t, i, r, 5, 5)
}

func TestToolBatchStreamOrder(t *testing.T) {
	i, d, r, _ := recordingTurn(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "id: 1\nevent: started\ndata: {}\n\n")
		fmt.Fprint(w, "id: 2\nevent: tool.call\ndata: {\"id\":\"a\"}\n\n")
		fmt.Fprintf(w, "id: 3\nevent: tool.update\ndata: {\"id\":\"a\",\"status\":\"completed\",\"output\":%q}\n\n", strings.Repeat("x", checkpointBytes))
		fmt.Fprint(w, "id: 4\nevent: tool.call\ndata: {\"id\":\"b\"}\n\n")
	}))
	defer server.Close()
	var c connection
	status := sandbox.ExecutionStatus{Execution: r.execution(), State: sandbox.Active}
	if err := c.openRecord(t.Context(), d, r, sandbox.RunnerAt(server.URL), status, time.Minute); err != nil {
		t.Fatal(err)
	}
	defer c.disconnect()
	for seq := uint64(1); seq <= 4; seq++ {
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
	i, d, r, runner := recordingTurn(t)
	c := openRecording(t, d, r, runner, time.Minute)
	given := i.service.Turn(t)
	given.Tell("started", started)
	applyNext(t, d, c)
	for j := range toolBatchSize + 1 {
		given.Tell("tool.call", map[string]string{"id": fmt.Sprint(j)})
	}
	i.eventually("full tool window", func() bool { return len(c.stream.tools) == toolBatchSize })
	applyNext(t, d, c)
	const through = toolBatchSize + 1
	saved := checkpoint(t, i, r, through, through)
	if len(saved.Items) != toolBatchSize {
		t.Fatal(len(saved.Items))
	}
	// Only the first call was published before the old writer left.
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
	i.eventually("tools on both sides of the replay target", func() bool { return len(c.stream.tools) == 2 })
	applyNext(t, next, c)
	s := checkpoint(t, i, owner, through+1, through+1)
	if len(s.Items) != toolBatchSize+1 || s.Clock.Replay.Through != 0 {
		t.Fatal("crossed the replay boundary")
	}
	batch, err := next.events.Read(ctx, r.turn.ID, events.OutputID(2), 0)
	if err != nil || len(batch) != 1 || batch[0].Prev != fmt.Sprint(through) {
		t.Fatal(batch, err)
	}
	applyNext(t, next, c)
	s = checkpoint(t, i, owner, through+2, through+2)
	if !strings.Contains(string(s.Items[0].Item), "completed") || len(s.Items) != toolBatchSize+1 {
		t.Fatal("failed to edit the recovered item")
	}
}

func TestToolBatchRace(t *testing.T) {
	for _, race := range []string{"answer", "writer", "invalid update"} {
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
			case "invalid update":
				count++
				given.Tell("tool.update", map[string]string{"status": "failed"})
			}
			i.eventually("tools queued", func() bool { return len(c.stream.tools) == count })
			if race == "writer" {
				nextOutput(t, c)
				_, err := d.apply(ctx, c)
				tail, readErr := d.events.Tail(ctx, r.turn.ID)
				if readErr != nil || tail != events.OutputID(2) {
					t.Fatal(tail, readErr)
				}
				if !errors.Is(err, store.ErrChanged) || len(c.outputs) != 0 || len(checkpoint(t, i, r, 2, 2).Items) != 1 {
					t.Fatal("lost writer saved or published tools", err)
				}
				return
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
			} else if _, err := d.apply(ctx, c); !errors.Is(err, turnrecord.ErrConflict) || checkpoint(t, i, r, 4, 4).Checkpoint != s.Checkpoint {
				t.Fatal("invalid update advanced the record", err)
			}
		})
	}
}
