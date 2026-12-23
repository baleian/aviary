package tui

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	v1 "aviary/api/v1"
	"aviary/cli/internal/chat"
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

func TestLiveToolSources(t *testing.T) {
	var b turnBlock
	b.tool([]byte(`{"id":"draw","content":[{"type":"text","text":"old"}]}`), nil)
	refs := []v1.Excerpt{{Source: v1.Source{Item: 1, Field: "content", Generation: 5}}, {Source: v1.Source{Item: 1, Field: "content.data", Generation: 5}}}
	b.tool([]byte(`{"id":"draw"}`), map[string]any{chat.Activity: map[string]any{"excerpts": refs}})
	b.tool([]byte(`{"id":"draw","status":"completed"}`), nil)
	if len(b.items) != 1 || len(b.items[0].Content) != 0 || len(b.excerpts) != 2 || b.excerpts[0].Generation != 5 {
		t.Fatal("did not replace old content with both sources")
	}
	b.tool([]byte(`{"id":"draw","content":[{"type":"text","text":"new"}]}`), nil)
	if len(b.excerpts) != 0 || len(b.items[0].Content) != 1 || b.items[0].Content[0].Text != "new" {
		t.Fatal("inline replacement kept stale sources")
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
		ref := v1.Excerpt{Source: v1.Source{TurnID: "t", Item: 2, Field: "output", Generation: 1, End: 8000}}
		b.tool([]byte(`{"id":"draw"}`), map[string]any{chat.Activity: map[string]any{"excerpts": []v1.Excerpt{ref}}})
		b.tool([]byte(`{"id":"draw","output":"small"}`), nil)
		if len(b.excerpts) != 0 {
			t.Errorf("saved=%t: inline result kept old sources: %+v", saved, b.excerpts)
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
