package api

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aext/structuredinput"
	"github.com/google/uuid"

	"aviary/supervisor/store"
)

func TestAsked(t *testing.T) {
	since := time.Date(2026, 12, 1, 9, 0, 0, 123456789, time.UTC)
	turn := store.Turn{ID: uuid.New(), SessionID: uuid.New()}
	task := &a2a.Task{ID: a2a.TaskID(turn.ID.String()), ContextID: turn.SessionID.String()}
	request, err := asking(json.RawMessage(`{"id": "7", "tool_call": {"id": "t1", "title": "rm -r build", "kind": "execute"},
		"options": [{"id": "once", "name": "Once", "kind": "allow_once"}, {"id": "never", "name": "Never", "kind": "reject_once"}]}`), since)
	if err != nil {
		t.Fatal(err)
	}

	// The status asks with text, with the tool call and with the schema of
	// the answer, and is as old as the request, by the millisecond.
	status := request.status(turn, task)
	if status.State != a2a.TaskStateInputRequired || !status.Timestamp.Equal(since.Truncate(time.Millisecond)) {
		t.Errorf("status = %+v", status)
	}
	asks := status.Message
	if asks.Role != a2a.MessageRoleAgent || asks.TaskID != task.ID || asks.ContextID != task.ContextID || asks.ID == "" ||
		asks.ID != request.status(turn, task).Message.ID || len(asks.Parts) != 3 {
		t.Fatalf("status message = %+v", asks)
	}
	if text := asks.Parts[0].Text(); text != "Permission required: rm -r build.\nReply with one of: Once, Never." {
		t.Errorf("the request is asked as %q", text)
	}
	if call, _ := asks.Parts[1].Data().(map[string]any)["toolCall"].(map[string]any); call["id"] != "t1" || call["kind"] != "execute" {
		t.Errorf("the tool call is told as %+v", asks.Parts[1].Data())
	}
	pending, err := structuredinput.PendingRequest(&a2a.Task{Status: status})
	if err != nil || pending == nil || pending.ID != "7" || asks.Parts[2].MediaType != structuredinput.SchemaMediaType {
		t.Fatalf("the status asks for the input %+v: %v", pending, err)
	}
	schema, choice := pending.Schema, pending.Schema.Properties["option"]
	if schema.Type != "object" || schema.Title != "rm -r build" || !slices.Equal(schema.Required, []string{"option"}) ||
		choice == nil || choice.Type != "string" || len(choice.OneOf) != 2 ||
		*choice.OneOf[0].Const != "once" || choice.OneOf[0].Title != "Once" || *choice.OneOf[1].Const != "never" || choice.OneOf[1].Title != "Never" {
		encoded, _ := json.Marshal(schema)
		t.Errorf("schema = %s", encoded)
	}

	input := func(id string, data any) *a2a.Part {
		t.Helper()
		part, err := structuredinput.NewResponsePart(id, data)
		if err != nil {
			t.Fatal(err)
		}
		return part
	}
	option := func(id string) map[string]any { return map[string]any{"option": id} }
	for name, row := range map[string]struct {
		parts []*a2a.Part
		// option is the option that the message chooses, or empty if the
		// request is asked again, with why in its text.
		option, why string
	}{
		"an input":                               {[]*a2a.Part{input("7", option("never"))}, "never", ""},
		"an input with text":                     {[]*a2a.Part{a2a.NewTextPart("Go on."), input("7", option("once"))}, "once", ""},
		"an input that names no request":         {[]*a2a.Part{input("", option("once"))}, "once", ""},
		"data that is not marked as an input":    {[]*a2a.Part{a2a.NewDataPart(option("once"))}, "once", ""},
		"the ID of an option":                    {[]*a2a.Part{a2a.NewTextPart("never")}, "never", ""},
		"the name of an option in another case":  {[]*a2a.Part{a2a.NewTextPart("  ONCE\n")}, "once", ""},
		"other text":                             {[]*a2a.Part{a2a.NewTextPart("yes, once")}, "", "none of the options"},
		"no text":                                {nil, "", "none of the options"},
		"an input with an option of none":        {[]*a2a.Part{input("7", option("always"))}, "", "not as the schema has it"},
		"an input without an option":             {[]*a2a.Part{input("7", map[string]any{"choice": "once"})}, "", "not as the schema has it"},
		"an input for another request":           {[]*a2a.Part{input("8", option("once"))}, "", "answers another request"},
		"two inputs":                             {[]*a2a.Part{input("7", option("once")), input("7", option("never"))}, "", "more than one answer"},
		"unmarked data that the schema refuses":  {[]*a2a.Part{a2a.NewDataPart(option("always"))}, "", "none of the options"},
		"the name of an option and refused data": {[]*a2a.Part{a2a.NewTextPart("once"), a2a.NewDataPart(option("always"))}, "", "none of the options"},
	} {
		chosen, again, err := request.chosen(t.Context(), task, a2a.NewMessageForTask(a2a.MessageRoleUser, task, row.parts...))
		switch {
		case err != nil:
			t.Errorf("%s: %v", name, err)
		case row.option != "" && (chosen != row.option || again != nil):
			t.Errorf("%s chooses %q and is asked again with %+v, want %q", name, chosen, again, row.option)
		case row.option == "" && (chosen != "" || again == nil):
			t.Errorf("%s chooses %q, want the request asked again", name, chosen)
		case row.option == "":
			text := again.Message.Parts[0].Text()
			retried, err := structuredinput.PendingRequest(&a2a.Task{Status: *again})
			if again.State != a2a.TaskStateInputRequired || !again.Timestamp.Equal(*status.Timestamp) || !strings.Contains(text, row.why) ||
				!strings.Contains(text, "Permission required: rm -r build.") || err != nil || retried == nil || retried.ID != "7" {
				t.Errorf("%s is asked again with %+v, text %q, request %+v: %v", name, again, text, retried, err)
			}
		}
	}

	// A request that names neither a tool call nor options still asks, and
	// takes no answer.
	bare, err := asking(json.RawMessage(`{"id": "8", "options": []}`), since)
	if err != nil {
		t.Fatal(err)
	}
	if asks := bare.status(turn, task).Message; len(asks.Parts) != 2 || asks.Parts[0].Text() != "Permission required: a tool call." {
		t.Errorf("a request without a tool call is asked as %+v", asks.Parts)
	}
	if chosen, again, err := bare.chosen(t.Context(), task, a2a.NewMessageForTask(a2a.MessageRoleUser, task, input("8", option("once")))); err != nil || chosen != "" || again == nil {
		t.Errorf("an answer to a request without options chooses %q: %v", chosen, err)
	}
	for request, what := range map[string]string{
		`{"id": "9", "tool_call": {"id": "t9", "kind": "edit"}, "options": []}`: "edit",
		`{"id": "9", "tool_call": {"id": "t9"}, "options": []}`:                 "tool call t9",
	} {
		named, err := asking(json.RawMessage(request), since)
		if err != nil || named.what() != what {
			t.Errorf("the request %s asks for %q, %v; want %q", request, named.what(), err, what)
		}
	}
	// Text answers with the ID of an option or with its name, in any case.
	named, err := asking(json.RawMessage(`{"id": "9", "options": [{"id": "a1", "name": "Allow"}, {"id": "r1", "name": "Reject"}]}`), since)
	if err != nil {
		t.Fatal(err)
	}
	for typed, option := range map[string]string{"A1": "a1", "allow": "a1", "r1": "r1", "REJECT": "r1", "a": "", "Allow it": ""} {
		chosen, again, err := named.chosen(t.Context(), task, a2a.NewMessageForTask(a2a.MessageRoleUser, task, a2a.NewTextPart(typed)))
		if err != nil || chosen != option || (again == nil) != (option != "") {
			t.Errorf("the text %q chooses %q and is asked again with %+v, %v; want %q", typed, chosen, again, err, option)
		}
	}
	// An option without a name is asked for by its ID.
	unnamed, err := asking(json.RawMessage(`{"id": "9", "options": [{"id": "allow"}, {"id": "deny", "name": "Deny"}]}`), since)
	if err != nil || !strings.HasSuffix(unnamed.parts("")[0].Text(), "Reply with one of: allow, Deny.") {
		t.Errorf("options without names are asked as %q: %v", unnamed.parts("")[0].Text(), err)
	}
	if _, err := asking(json.RawMessage(`{"id": `), since); err == nil {
		t.Error("a request that is not JSON was taken")
	}
}
