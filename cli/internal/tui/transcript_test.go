package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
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
