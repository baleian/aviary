package tui

import (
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
