package tui

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	v1 "aviary/api/v1"
)

func TestDiffSummaryAndPreview(t *testing.T) {
	entry := content{Type: "diff", Path: "a.go", OldText: "one\ntwo\nthree\n", NewText: "one\n2\nthree\nfour\n"}
	if got := changes([]content{entry, {Type: "text"}}); len(got) != 1 || got[0] != "a.go  +2 −1" {
		t.Errorf("changes = %q", got)
	}
	out := ansi.Strip(strings.Join(diffPreview(entry, true, 2, 40), "\n"))
	if want := "--- a.go\n+++ a.go\n- two\n+ 2\n… 1 more lines"; out != want {
		t.Errorf("preview:\n%s\nwant:\n%s", out, want)
	}
}

// What the agent says that is not text shows by its name or its type.
func TestWhatTheAgentSaysBesidesText(t *testing.T) {
	b := blockOf(v1.Turn{ID: "t1", State: v1.TurnCompleted})
	b.apply("message.delta", []byte(`{"text": "Here:", "begins": true}`))
	b.apply("message.delta", []byte(`{"content": {"type": "image", "data": "AAAA", "mimeType": "image/png"}, "begins": true}`))
	b.apply("message.delta", []byte(`{"content": {"type": "resource_link", "uri": "file:///a.csv", "name": "a.csv"}}`))
	b.apply("message.delta", []byte(`{"text": "Done.", "begins": true}`))
	if len(b.items) != 3 || len(b.items[1].Content) != 2 {
		t.Fatalf("items = %+v", b.items)
	}
	shown := ansi.Strip(b.render(view{width: 80}))
	for _, want := range []string{"Here:", "[image/png]", "[a.csv]", "Done."} {
		if !strings.Contains(shown, want) {
			t.Errorf("the turn does not show %q:\n%s", want, shown)
		}
	}
}

// A turn's end and an approval tell who cancelled and who answered.
func TestWhoCancelledAndAnswered(t *testing.T) {
	alice := &v1.Sender{Issuer: "i", Subject: "s", Name: "alice"}
	approval := item{Type: "approval", OptionID: "once", AnsweredBy: alice}
	approval.ToolCall.Title = "rm -r build"
	approval.Options = []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}{{ID: "once", Name: "Allow once"}}
	b := blockOf(v1.Turn{ID: "t1", State: v1.TurnCancelled, CancelledBy: alice})
	b.items = []item{approval}
	shown := ansi.Strip(b.render(view{width: 80}))
	for _, want := range []string{"■ cancelled by alice", "rm -r build → Allow once · alice"} {
		if !strings.Contains(shown, want) {
			t.Errorf("the turn does not show %q:\n%s", want, shown)
		}
	}
}

func TestLiveBodies(t *testing.T) {
	b := turnBlock{id: "t"}
	at := func(want ...string) {
		t.Helper()
		var got []string
		for _, ref := range b.excerpts {
			got = append(got, fmt.Sprintf("%d%s=%s", ref.Item, ref.At, ref.ID))
		}
		if !slices.Equal(got, want) {
			t.Fatalf("the turn has %v, want %v", got, want)
		}
	}
	b.tool([]byte(`{"id":"draw","content":[{"type":"text","text":"old"}]}`))
	b.tool([]byte(`{"id":"draw","output":"begin","content":[{"type":"image","data":""}],"bodies":[{"at":"/content/0/data","body":"3","end":80000},{"at":"/output","body":"4","end":9000}]}`))
	b.tool([]byte(`{"id":"draw","status":"completed"}`))
	at("1/content/0/data=3", "1/output=4")
	if len(b.items) != 1 || b.items[0].Content[0].Type != "image" {
		t.Fatalf("the tool has %+v", b.items)
	}
	b.apply("message.delta", []byte(`{"begins":true,"content":{"type":"image","data":"iVBO"}}`))
	b.apply("message.delta", []byte(`{"content":{"type":"image","data":""},"bodies":[{"at":"/content/data","body":"9","end":60000}]}`))
	b.apply("plan.update", []byte(`{"entries":null,"bodies":[{"at":"/entries","body":"11","end":5000,"json":true}]}`))
	b.apply("approval.requested", []byte(`{"id":"1","tool_call":{"title":"begin"},"bodies":[{"at":"/tool_call/title","body":"13","end":5000}]}`))
	at("1/content/0/data=3", "1/output=4", "2/content/1/data=9", "3/entries=11", "4/tool_call/title=13")
	b.apply("plan.update", []byte(`{"entries":[]}`))
	b.tool([]byte(`{"id":"draw","content":[{"type":"text","text":"new"}]}`))
	at("1/output=4", "2/content/1/data=9", "4/tool_call/title=13")
	if len(b.items) != 4 || b.items[0].Content[0].Text != "new" {
		t.Fatalf("the turn has %+v", b.items)
	}
}

func TestSurfaceItemPositions(t *testing.T) {
	for _, saved := range []bool{false, true} {
		b := &turnBlock{}
		if saved {
			b = blockOf(v1.Turn{Items: []json.RawMessage{json.RawMessage(`{"type":"surface","id":"chart"}`)}})
		}
		for range 2 {
			b.apply("surface.update", []byte(`{"id":"chart","message":{"updateComponents":{"surfaceId":"chart"}}}`))
		}
		b.tool([]byte(`{"id":"draw","output":"begin","bodies":[{"at":"/output","body":"3","end":8000}]}`))
		if len(b.excerpts) != 1 || b.excerpts[0].Item != 2 {
			t.Errorf("saved=%t: the output of the second item is %+v", saved, b.excerpts)
		}
		b.apply("surface.waiting", []byte(`{"id":"chart","request":"1"}`))
		b.apply("surface.cancelled", []byte(`{"id":"chart","request":"1"}`))
		b.apply("surface.waiting", []byte(`{"id":"chart","request":"2"}`))
		if len(b.items) != 2 || b.items[0].Type != "surface" || b.items[1].ID != "draw" {
			t.Errorf("saved=%t: expected only the surface and tool before an answer, got %+v", saved, b.items)
		}
		b.apply("surface.answered", []byte(`{"id":"chart","request":"2","text":"done"}`))
		if len(b.items) != 3 || b.items[2].Type != "answer" {
			t.Errorf("saved=%t: expected one surface, one tool and one answer, got %+v", saved, b.items)
		}
	}
}

func TestFileOperationsInApproval(t *testing.T) {
	var call toolCall
	if err := json.Unmarshal([]byte(`{"content":[{"type":"diff","changes":[{"operation":"move","oldPath":"/old","path":"/new"}]},{"type":"diff","changes":[{"operation":"modify","path":"/file"}],"patch":{"format":"git_patch","text":"-alpha\n+beta\n"}}]}`), &call); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(changes(call.Content), ","); got != "move /new from /old,modify /file" {
		t.Fatal(got)
	}
	got := ansi.Strip(strings.Join(call.preview(80), "\n"))
	for _, text := range []string{"move /new from /old", "modify /file", "-alpha", "+beta"} {
		if !strings.Contains(got, text) {
			t.Error(got)
		}
	}
}
