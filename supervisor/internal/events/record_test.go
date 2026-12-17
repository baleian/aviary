package events

import (
	"errors"
	"testing"

	"aviary/supervisor/internal/turnrecord"
)

// A record has the approval requests of the turn's harness: what each asks,
// the first answer that a person gave, and whether it still waits.
func TestRecordTellsWhatTheHarnessAsks(t *testing.T) {
	record := turnrecord.New()
	if asked := record.Requests(); len(asked) != 0 {
		t.Errorf("a turn without requests asks %+v", asked)
	}
	first := `{"id": "1", "tool_call": {"id": "t1"}, "options": [{"id": "once", "kind": "allow_once"}]}`
	for _, event := range []struct {
		kind, data string
		want       error
	}{
		// An answer to a request that the events have not told is dropped.
		{ApprovalAnswered, `{"id": "1", "option_id": "early"}`, turnrecord.ErrConflict},
		{turnrecord.ApprovalRequested, first, nil},
		{turnrecord.ApprovalRequested, `{"id": "2", "tool_call": {"id": "t2"}, "options": []}`, nil},
		{ApprovalAnswered, `{"id": "1", "option_id": "once"}`, nil},
		{ApprovalAnswered, `{"id": "1", "option_id": "never"}`, turnrecord.ErrConflict},
		{turnrecord.ApprovalResolved, `{"id": "2", "outcome": "cancelled"}`, nil},
	} {
		if _, err := (Event{Type: event.kind, Data: event.data}).Apply(record); !errors.Is(err, event.want) {
			t.Fatalf("add %s %s: %v", event.kind, event.data, err)
		}
	}
	asked := record.Requests()
	if len(asked) != 2 {
		t.Fatalf("asked = %+v, want the two requests", asked)
	}
	if got := asked[0]; got.ID != "1" || string(got.Question) != first || got.OptionID != "once" || got.Resolved {
		t.Errorf("the first request = %+v, want it answered with the first answer, and not resolved", got)
	}
	if got := asked[1]; got.ID != "2" || got.OptionID != "" || !got.Resolved {
		t.Errorf("the second request = %+v, want it resolved without an answer", got)
	}
	if _, err := (Event{Type: ApprovalAnswered, Data: `{"id": 1}`}).Apply(record); err == nil {
		t.Error("an answer that cannot be read was added")
	}
	// The answers are not items of the turn.
	if items, err := record.Items(); err != nil || len(items) != 2 {
		t.Errorf("items = %s, %v, want the two requests", items, err)
	}
}

// A call that waits on a surface is a request of the turn, numbered with the
// approval requests, which a person's reply answers.
func TestRecordTellsWhatWaitsOnASurface(t *testing.T) {
	turn := turnrecord.New()
	add := func(kind, data string, want error) {
		t.Helper()
		if _, err := (Event{Type: kind, Data: data}).Apply(turn); !errors.Is(err, want) {
			t.Fatalf("add %s %s: %v", kind, data, err)
		}
	}
	add(turnrecord.SurfaceUpdate, `{"id": "mail", "message": {"version": "1.0", "createSurface": {"surfaceId": "mail"}}}`, nil)
	// A call may wait only on a surface of its turn.
	if _, err := turn.Add(turnrecord.SurfaceWaiting, `{"id": "other", "request": "1"}`); err == nil {
		t.Error("a wait on a surface that the turn did not draw is taken")
	}
	add(turnrecord.ApprovalRequested, `{"id": "1", "tool_call": {"id": "t1"}, "options": []}`, nil)
	add(turnrecord.SurfaceWaiting, `{"id": "mail", "request": "2"}`, nil)
	if _, err := turn.Add(turnrecord.SurfaceWaiting, `{"id":"mail","request":"1"}`); err == nil {
		t.Error("a surface claimed an approval's request ID")
	}
	if _, err := turn.Add(turnrecord.ApprovalRequested, `{"id":"2"}`); err == nil {
		t.Error("an approval claimed a surface's request ID")
	}
	asked := turn.Requests()
	if len(asked) != 2 || asked[1].ID != "2" || asked[1].Surface != "mail" || asked[1].Answered() || asked[1].Resolved {
		t.Fatalf("asked = %+v", asked)
	}
	// An answer to an approval request is not one on a surface, and the
	// first reply stands.
	add(ApprovalAnswered, `{"id": "2", "option_id": "once"}`, turnrecord.ErrConflict)
	add(SurfaceReplied, `{"request": "2", "reply": {"text": "Send"}}`, nil)
	add(SurfaceReplied, `{"request": "2", "reply": {"text": "Later"}}`, turnrecord.ErrConflict)
	if asked := turn.Requests()[1]; asked.OptionID != "" || string(asked.Reply) != `{"text": "Send"}` {
		t.Errorf("the wait after the answers = %+v", asked)
	}
	add(turnrecord.SurfaceCancelled, `{"id": "mail", "request": "2"}`, nil)
	if asked := turn.Requests()[1]; !asked.Resolved {
		t.Errorf("the wait after it was cancelled = %+v", asked)
	}
	for _, data := range []string{`{"id": "mail"}`, `{"id": "mail", "request": "9"}`, `{"id": "other", "request": "2"}`} {
		if _, err := turn.Add(turnrecord.SurfaceAnswered, data); err == nil {
			t.Errorf("add surface.answered %s: want an error", data)
		}
	}
}
