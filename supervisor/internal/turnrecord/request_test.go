package turnrecord

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
)

func addEvent(t *testing.T, r *Record, kind, data string) {
	t.Helper()
	if _, err := r.Add(kind, data); err != nil {
		t.Fatalf("%s %s: %v", kind, data, err)
	}
}

func TestConflictingAnswersLeaveNoEdits(t *testing.T) {
	r := New()
	addEvent(t, r, ApprovalRequested, `{"id":"1","options":[{"id":"once"}],"tool_call":{"n":9007199254740993,"title":"a\u0000b"}}`)
	addEvent(t, r, SurfaceUpdate, `{"id":"mail","message":{}}`)
	addEvent(t, r, SurfaceWaiting, `{"id":"mail","request":"2"}`)
	approved := Answer{OptionID: "once", Message: json.RawMessage(`{"messageId":"a","n":9007199254740993}`), By: &Person{Issuer: "i", Subject: "s", Name: "Ada"}}
	sent := Answer{Reply: json.RawMessage(`{"text":"Send","data":{"n":9007199254740993}}`), Message: json.RawMessage(`{"messageId":"s"}`)}
	if err := r.Accept("1", approved); err != nil {
		t.Fatal(err)
	}
	if err := r.Accept("2", sent); err != nil {
		t.Fatal(err)
	}
	r.MarkSaved()
	before := r.Requests()
	retry := approved
	retry.By = &Person{Issuer: "i", Subject: "s", Name: "New name"}
	retry.Message = json.RawMessage(`{"n":9007199254740993,"messageId":"\u0061"}`)
	if err := r.Accept("1", retry); err != nil {
		t.Fatal(err)
	}
	addEvent(t, r, ApprovalRequested, `{"options":[{"id":"once"}],"tool_call":{"title":"a\u0000b","n":9007199254740993},"id":"\u0031"}`)
	addEvent(t, r, SurfaceWaiting, `{"id":"mail","request":"2"}`)
	otherBody, otherPerson, otherChoice := approved, approved, approved
	otherBody.Message = json.RawMessage(`{"messageId":"a","n":9007199254740992}`)
	otherPerson.By = &Person{Issuer: "other", Subject: "s"}
	otherChoice.OptionID = "never"
	for _, answer := range []Answer{otherBody, otherPerson, otherChoice, sent} {
		if err := r.Accept("1", answer); !errors.Is(err, ErrConflict) {
			t.Errorf("accepted conflicting answer %+v: %v", answer, err)
		}
	}
	for _, event := range []struct{ kind, data string }{
		{ApprovalRequested, `{"id":"1","options":[{"id":"once"}],"tool_call":{"n":9007199254740992,"title":"a\u0000b"}}`},
		{ApprovalResolved, `{"id":"1","outcome":"selected","option_id":"never"}`},
		{ApprovalResolved, `{"id":"1","outcome":"cancelled","option_id":"once"}`},
		{SurfaceAnswered, `{"id":"mail","request":"2","text":"Send","data":{"n":9007199254740992}}`},
		{SurfaceAnswered, `{"id":"mail","request":"2","text":"Send","action":{"name":"x"},"data":{"n":9007199254740993}}`},
		{SurfaceCancelled, `{"id":"mail","request":"1"}`},
	} {
		if _, err := r.Add(event.kind, event.data); !errors.Is(err, ErrConflict) {
			t.Errorf("accepted %s %s: %v", event.kind, event.data, err)
		}
	}
	if changes, err := r.ChangedItems(); err != nil || len(changes) != 0 || !reflect.DeepEqual(before, r.Requests()) {
		t.Fatalf("conflicts changed the record: %+v %+v %v", changes, r.Requests(), err)
	}
	addEvent(t, r, ApprovalResolved, `{"id":"1","outcome":"selected","option_id":"once"}`)
	addEvent(t, r, SurfaceCancelled, `{"id":"mail","request":"2"}`)
	r.MarkSaved()
	if _, err := r.Add(ApprovalResolved, `{"id":"1","outcome":"cancelled"}`); !errors.Is(err, ErrConflict) {
		t.Fatalf("cancel after selection: %v", err)
	}
	if _, err := r.Add(SurfaceAnswered, `{"id":"mail","request":"2","text":"Send"}`); !errors.Is(err, ErrConflict) {
		t.Fatalf("answer after cancellation: %v", err)
	}
	if changes, err := r.ChangedItems(); err != nil || len(changes) != 0 {
		t.Fatalf("reversed a resolution: %+v %v", changes, err)
	}
}

func TestSurfaceConfirmation(t *testing.T) {
	r := New()
	addEvent(t, r, SurfaceUpdate, `{"id":"mail","message":{}}`)
	addEvent(t, r, SurfaceWaiting, `{"id":"mail","request":"2"}`)
	for _, data := range []string{
		`{"id":"mail","request":"2","text":"Send","answer":{"messageId":"forged"}}`,
		`{"id":"mail","request":"2","text":"Send","answered_by":{"subject":"s"}}`,
		`{"id":"mail","request":"2","data":{}}`,
	} {
		if _, err := r.Add(SurfaceAnswered, data); err == nil {
			t.Fatalf("accepted %s", data)
		}
	}
	const confirmed = `{"id":"mail","request":"2","text":"Send","data":{"x":1}}`
	addEvent(t, r, SurfaceAnswered, confirmed)
	items, err := r.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	restored, err := Restore(items, r.Requests())
	if err != nil {
		t.Fatal(err)
	}
	// A second confirmation at a new position cannot prove which data
	// belonged to the first one. It must never append the answer twice.
	for _, data := range []string{confirmed, `{"id":"mail","request":"2","text":"Other"}`} {
		if _, err := restored.Add(SurfaceAnswered, data); !errors.Is(err, ErrConflict) {
			t.Fatalf("second confirmation: %v", err)
		}
	}
	if _, err := restored.Add(SurfaceCancelled, `{"id":"mail","request":"2"}`); !errors.Is(err, ErrConflict) {
		t.Fatalf("cancel after answer: %v", err)
	}
	checkRecord(t, r, restored)
}

func TestOnlyWaits(t *testing.T) {
	const (
		approval = `{"id":"1","options":[{"id":"once"}],"tool_call":{"id":"asked","title":"rm"}}`
		asked    = `{"id":"asked","status":"pending"}`
	)
	for _, test := range []struct {
		name   string
		events [][2]string
		accept string
		want   bool
	}{
		{name: "asks nothing", events: [][2]string{{messageDelta, `{"text":"a"}`}}},
		{name: "asks about its only call", events: [][2]string{{toolCall, asked}, {ApprovalRequested, approval}}, want: true},
		{name: "asks about a call that it says runs", events: [][2]string{{toolCall, `{"id":"asked","status":"in_progress"}`}, {ApprovalRequested, approval}}, want: true},
		{name: "after calls that ended", events: [][2]string{
			{toolCall, `{"id":"a","status":"pending"}`}, {toolUpdate, `{"id":"a","status":"completed"}`}, {toolCall, `{"id":"b","status":"failed"}`},
			{toolCall, asked}, {ApprovalRequested, approval},
		}, want: true},
		{name: "beside a call that runs", events: [][2]string{{ApprovalRequested, approval}, {toolCall, `{"id":"b","status":"in_progress"}`}}},
		{name: "beside a call without a status", events: [][2]string{{toolCall, `{"id":"b"}`}, {ApprovalRequested, approval}}},
		{name: "has an answer", events: [][2]string{{ApprovalRequested, approval}}, accept: "1"},
		{name: "went on", events: [][2]string{{ApprovalRequested, approval}, {ApprovalResolved, `{"id":"1","outcome":"cancelled"}`}}},
		{name: "asks on a surface", events: [][2]string{{SurfaceUpdate, `{"id":"mail","message":{}}`}, {SurfaceWaiting, `{"id":"mail","request":"2"}`}}, want: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := New()
			for _, event := range test.events {
				addEvent(t, r, event[0], event[1])
			}
			if test.accept != "" {
				if err := r.Accept(test.accept, Answer{OptionID: "once", Message: json.RawMessage(`{"messageId":"m"}`)}); err != nil {
					t.Fatal(err)
				}
			}
			if got := r.OnlyWaits(); got != test.want {
				t.Errorf("OnlyWaits = %t, want %t", got, test.want)
			}
		})
	}
}

func TestAnswerKind(t *testing.T) {
	q := Request{Question: json.RawMessage(`{"options":[{"id":"once","kind":"allow_once"}]}`)}
	if got := q.AnswerKind("once"); got != "allow_once" {
		t.Fatal(got)
	}
	if got := q.AnswerKind("missing"); got != "" {
		t.Fatal(got)
	}
	if got := (Request{Surface: "form"}).AnswerKind(""); got != "answered" {
		t.Fatal(got)
	}
}

func TestCheckReplay(t *testing.T) {
	const question = `{"id":"1","options":[{"id":"once"}],"tool_call":{"n":9007199254740993}}`
	const selected = `{"id":"1","outcome":"selected","option_id":"once"}`
	const message = `{"text":"ok","message_id":null}`
	const drawn = `{"id":"s","message":{"x":1}}`
	const confirmed = `{"id":"s","request":"2","text":"Send","data":{"x":1}}`
	build := func(text, ask, resolve, draw, answer string, accept bool) *Record {
		r := New()
		addEvent(t, r, messageDelta, text)
		addEvent(t, r, ApprovalRequested, ask)
		if accept {
			if err := r.Accept("1", Answer{OptionID: "once", Message: json.RawMessage(`{"messageId":"a"}`), By: &Person{Issuer: "i", Subject: "s"}}); err != nil {
				t.Fatal(err)
			}
		}
		addEvent(t, r, ApprovalResolved, resolve)
		addEvent(t, r, SurfaceUpdate, draw)
		addEvent(t, r, SurfaceWaiting, `{"id":"s","request":"2"}`)
		addEvent(t, r, SurfaceAnswered, answer)
		return r
	}
	saved := build(message, question, selected, drawn, confirmed, true)
	if err := saved.CheckReplay(build(message, `{"id":"\u0031","tool_call":{"n":9007199254740993},"options":[{"id":"once"}]}`, selected, drawn, confirmed, false)); err != nil {
		t.Fatal(err)
	}
	for name, other := range map[string]*Record{
		"missing message ID": build(`{"text":"ok"}`, question, selected, drawn, confirmed, false),
		"different options":  build(message, `{"id":"1","options":[],"tool_call":{"n":9007199254740993}}`, selected, drawn, confirmed, false),
		"different number":   build(message, `{"id":"1","options":[{"id":"once"}],"tool_call":{"n":9007199254740992}}`, selected, drawn, confirmed, false),
		"cancelled":          build(message, question, `{"id":"1","outcome":"cancelled"}`, drawn, confirmed, false),
		"different surface":  build(message, question, selected, `{"id":"s","message":{"x":2}}`, confirmed, false),
		"different reply":    build(message, question, selected, drawn, `{"id":"s","request":"2","text":"Later","data":{"x":1}}`, false),
		"different data":     build(message, question, selected, drawn, `{"id":"s","request":"2","text":"Send","data":{"x":2}}`, false),
	} {
		if err := saved.CheckReplay(other); !errors.Is(err, ErrConflict) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
