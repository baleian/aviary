package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"

	v1 "aviary/api/v1"
)

func TestTheInputWalksThroughSentMessages(t *testing.T) {
	s := newChat(&env{ctx: t.Context()}, v1.Space{}, v1.Agent{}, v1.Session{ID: "s1"})
	s.put(&turnBlock{id: "t1", seq: 1, said: "first", state: v1.TurnCompleted})
	s.put(&turnBlock{id: "t2", seq: 2, said: "second", state: v1.TurnCompleted})
	s.input.SetValue("draft")

	s.key(tea.KeyPressMsg{Code: tea.KeyUp})
	if got := s.input.Value(); got != "second" {
		t.Fatalf("the input holds %q after up, want the newest message", got)
	}
	s.key(tea.KeyPressMsg{Code: tea.KeyUp})
	if got := s.input.Value(); got != "first" {
		t.Fatalf("the input holds %q after up twice, want the one before", got)
	}
	s.key(tea.KeyPressMsg{Code: tea.KeyDown})
	s.key(tea.KeyPressMsg{Code: tea.KeyDown})
	if got := s.input.Value(); got != "draft" {
		t.Fatalf("the input holds %q after down, want what it held before", got)
	}
}

func TestSlashCommandsComplete(t *testing.T) {
	s := newChat(&env{ctx: t.Context()}, v1.Space{}, v1.Agent{}, v1.Session{ID: "s1"})
	s.input.SetValue("/ti")
	if matches := s.matching(); len(matches) != 1 || matches[0].name != "/title" {
		t.Fatalf("/ti matches %v, want /title", matches)
	}
	s.key(tea.KeyPressMsg{Code: tea.KeyTab})
	if got := s.input.Value(); got != "/title " {
		t.Fatalf("tab completes to %q, want %q", got, "/title ")
	}
	if len(s.matching()) != 0 {
		t.Fatal("a command with its argument still shows the menu")
	}
}

// /shell is refused in a session that has not begun, and in someone else's.
func TestShellIsRefused(t *testing.T) {
	me := v1.Me{Kind: "person", Issuer: "https://idp.example.com", Subject: "ada"}
	carol := &v1.Sender{Issuer: "https://idp.example.com", Subject: "carol"}
	for session, want := range map[*v1.Session]string{
		{}:                       "The first message begins the session: then it has a sandbox.",
		{ID: "s5", Owner: carol}: "Refused: only the session's owner and administrators open a shell in its sandbox.",
	} {
		s := newChat(&env{ctx: t.Context(), me: me}, v1.Space{}, v1.Agent{}, *session)
		if command, ran := s.run("/shell"); !ran || command() != (statusMsg{text: want}) {
			t.Errorf("/shell in %+v shows %v, want %q", *session, command(), want)
		}
	}
}
