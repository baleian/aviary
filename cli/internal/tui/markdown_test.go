package tui

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestMarkdownKeepsCodeIndentedAndFlush(t *testing.T) {
	out := ansi.Strip(markdown("# Title\n\nSome **bold** and `code`.\n\n- one\n- two\n\n```go\nfunc f() {\n\treturn\n}\n```\n\n| a | b |\n|---|---|\n| 1 | 2 |\n", 40))
	if strings.HasPrefix(out, " ") || strings.HasPrefix(out, "\n") {
		t.Errorf("the text does not begin flush:\n%q", out)
	}
	if !strings.Contains(out, "func f() {") || !strings.Contains(out, "    return") {
		t.Errorf("a code block loses its indentation:\n%s", out)
	}
	for _, line := range strings.Split(out, "\n") {
		if ansi.StringWidth(line) > 40 {
			t.Errorf("a line is wider than 40 cells: %q", line)
		}
	}
}
