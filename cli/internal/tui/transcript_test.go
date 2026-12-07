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

// A message's files are shown by name after its text.
func TestTheFilesOfAMessage(t *testing.T) {
	message := `{"messageId":"m1","role":"ROLE_USER","parts":[{"text":"read these"},` +
		`{"url":"https://aviary.example.com/v1/files/f1","filename":"notes.txt","mediaType":"text/plain"},` +
		`{"raw":"aGk=","mediaType":"image/png"}]}`
	shown := ansi.Strip(blockOf(v1.Turn{ID: "t1", State: v1.TurnCompleted, Message: []byte(message)}).render(view{width: 80}))
	if !strings.Contains(shown, "› read these [notes.txt, image/png]") {
		t.Errorf("the turn shows:\n%s\nwant its files by name", shown)
	}
}
