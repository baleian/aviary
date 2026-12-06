package tui

import (
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	v1 "aviary/api/v1"
)

// The cursor stays on its row when the rows change, and goes to the next
// row if its row is gone.
func TestTheCursorKeepsItsRow(t *testing.T) {
	var l list
	set := func(names ...string) {
		var cells [][]string
		for _, n := range names {
			cells = append(cells, []string{n})
		}
		l.setTable([]string{"Name"}, cells, 0, names)
	}
	set("a", "b", "c")
	l.move(1)
	set("z", "a", "b", "c")
	if got := l.ids[l.index()]; got != "b" {
		t.Errorf("the cursor is on %q after a row came before it, want b", got)
	}
	set("z", "a", "c")
	if got := l.ids[l.index()]; got != "c" {
		t.Errorf("the cursor is on %q after its row went, want c", got)
	}
}

// A screen change clears what the status line says.
func TestAScreenChangeClearsTheStatus(t *testing.T) {
	_, api := serve(t, installation())
	a := open(t, api, "team-a")
	a.Update(statusMsg{text: "Someone changed it.", failed: true})
	a.Update(pushMsg{newHelp(nil)})
	if a.status.text != "" {
		t.Errorf("the status after a push is %q", a.status.text)
	}
	a.Update(statusMsg{text: "Another.", failed: true})
	a.Update(popMsg{})
	if a.status.text != "" {
		t.Errorf("the status after a pop is %q", a.status.text)
	}
}

// The head says which number is the context and which the tokens used, and
// a session that has ended shows only that.
func TestTheHeadOfASession(t *testing.T) {
	session := v1.Session{Usage: v1.Usage{TotalTokens: 54}}
	got := ansi.Strip(sessionState(session, "awake", &v1.ContextWindow{Used: 18}, true))
	if !strings.Contains(got, "context 18 · 54 tokens used") {
		t.Errorf("the head is %q", got)
	}
	now := time.Now()
	session.EndedAt = &now
	if got := ansi.Strip(sessionState(session, "awake", nil, false)); got != "ended" {
		t.Errorf("the head of a session that ended is %q", got)
	}
}
