package tui

import (
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// G goes to the last row, and g to the first.
func TestGoingToTheEnd(t *testing.T) {
	_, api := serve(t, installation())
	a := open(t, api, "")
	press(t, a, "G")
	if !strings.Contains(screenOf(a), "▸ team-a") {
		t.Errorf("G did not go to the last space:\n%s", screenOf(a))
	}
	press(t, a, "g")
	if !strings.Contains(screenOf(a), "▸ default") {
		t.Errorf("g did not go to the first space:\n%s", screenOf(a))
	}
}

// ? lists the keys of the screen, including those that its hints leave out.
func TestHelp(t *testing.T) {
	_, api := serve(t, installation())
	a := open(t, api, "team-a")
	press(t, a, "?")
	shows(t, a, "Keys", "Moving in a list", "ctrl+e", "In a conversation")
}

// A form that has changes asks before it is left.
func TestLeavingAFormWithChanges(t *testing.T) {
	_, api := serve(t, installation())
	a := open(t, api, "team-a")
	press(t, a, "p", "n")
	press(t, a, "esc")
	if strings.Contains(screenOf(a), "Discard your changes?") {
		t.Errorf("a form without changes asks:\n%s", screenOf(a))
	}
	press(t, a, "n")
	typing(t, a, "x")
	press(t, a, "esc")
	shows(t, a, "Discard your changes? y discards, any other key keeps editing")
	press(t, a, "n")
	shows(t, a, "New model provider")
	press(t, a, "esc", "y")
	shows(t, a, "Model providers")
}

// The A2A client's refusals read as the API's do.
func TestExplainingAnA2ARefusal(t *testing.T) {
	err := errors.New(`send message: unexpected HTTP status 401: {"message": "token expired"}`)
	if got, want := explain(err), "Sign-in required: token expired. Run aviary login, or pass a token with --token-file or $AVIARY_TOKEN_FILE."; got != want {
		t.Errorf("explain(%v) = %q, want %q", err, got, want)
	}
	if got := explain(errors.New("unexpected HTTP status 403")); got != "Refused: Forbidden" {
		t.Errorf("explain of a 403 = %q", got)
	}
}

// A table fits its columns to the width, and the footer says which rows
// show.
func TestTables(t *testing.T) {
	cells := [][]string{{"alpha", "one", "https://example.com/a/very/long/address"}, {"b", "two", "x"}}
	head, rows := table(40, 2, []string{"Name", "Kind", "URL"}, cells)
	if got := ansi.Strip(head); !strings.HasPrefix(got, "Name   Kind  URL") {
		t.Errorf("the head = %q", got)
	}
	if got := ansi.Strip(rows[0]); !strings.HasPrefix(got, "alpha  one   https://") || ansi.StringWidth(got) > 40 {
		t.Errorf("the first row = %q", got)
	}
	var l list
	l.setTable([]string{"A"}, [][]string{{"1"}, {"2"}, {"3"}, {"4"}}, 0, nil)
	if shown := ansi.Strip(l.view(20, 4)); !strings.Contains(shown, "1–2 / 4") {
		t.Errorf("the list shows %q, want the range", shown)
	}
}
