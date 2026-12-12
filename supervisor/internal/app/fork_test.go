package app

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/sandbox"
)

// A fork goes on from the last turn of a session, in a sandbox made from a
// snapshot of the session's, which it then owns: the tag that it was made
// from goes. It has copies of the session's turns and of the files that their
// messages named, which outlive the session's record.
func TestForkASession(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent()
	_, file := s.upload(agent, "notes.txt", "text/plain", strings.NewReader("to do"), 5)
	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON)
	sent := tell(t, remote, naming("", "read the file", file.URL))
	given := s.service.TurnWith(t, string(sent.ID))
	fork := "/v1/sessions/" + sent.ContextID + "/fork"
	if code := s.refused(http.StatusConflict, "POST", fork, ""); code != "session_busy" {
		t.Errorf("fork of a session whose turn runs: %s, want session_busy", code)
	}
	given.Tell("started", started)
	given.Tell("finished", finished)
	eventually(t, "the turn ends", func() bool {
		turn, err := s.store.Turn(context.Background(), uuid.MustParse(string(sent.ID)))
		return err == nil && turn.EndedAt != nil
	})

	var forked v1.Session
	if status := s.request("POST", fork, "", &forked); status != http.StatusCreated || forked.ForkedFrom != sent.ContextID ||
		forked.ID == sent.ContextID || forked.Sandbox != "asleep" || forked.LastTurn == nil || forked.LastTurn.Seq != 1 {
		t.Fatalf("fork = %d, %+v", status, forked)
	}
	copied := sandbox.ID(sandbox.AtespaceOf(given.Sandbox), uuid.MustParse(forked.ID))
	if s.service.State(given.Sandbox) != sandbox.Asleep || s.service.From(copied) == "" ||
		s.service.Woken(copied) != 1 || s.service.Durable(copied) != 1 || len(s.service.Tags()) != 0 {
		t.Errorf("the session's sandbox is %s; the fork's is from %q, woken %d times and durably asleep %d times; tags %v",
			s.service.State(given.Sandbox), s.service.From(copied), s.service.Woken(copied), s.service.Durable(copied), s.service.Tags())
	}
	var turns v1.Turns
	s.request("GET", "/v1/sessions/"+forked.ID+"/turns", "", &turns)
	named := regexp.MustCompile(regexp.QuoteMeta(driver.FilePath) + `([0-9a-f-]{36})`)
	var copiedFile string
	if len(turns.Turns) == 1 {
		if found := named.FindSubmatch(turns.Turns[0].Message); found != nil {
			copiedFile = string(found[1])
		}
	}
	if len(turns.Turns) != 1 || turns.Turns[0].ID == string(sent.ID) || turns.Turns[0].State != "completed" || copiedFile == "" || copiedFile == file.ID {
		t.Fatalf("turns of the fork = %+v, want a copy of the turn whose message names a copy of the file", turns.Turns)
	}

	s.service.Lose(given.Sandbox)
	eventually(t, "the session's sandbox is lost", func() bool {
		var session v1.Session
		s.request("GET", "/v1/sessions/"+sent.ContextID, "", &session)
		return session.Sandbox == "lost"
	})
	if code := s.refused(http.StatusConflict, "POST", fork, ""); code != "no_sandbox" {
		t.Errorf("fork of a session whose sandbox is lost: %s, want no_sandbox", code)
	}
	if status := s.request("DELETE", "/v1/sessions/"+sent.ContextID, "", nil); status != http.StatusOK {
		t.Fatalf("end: status %d", status)
	}
	if status := s.request("DELETE", "/v1/sessions/"+sent.ContextID+"/record", "", nil); status != http.StatusNoContent {
		t.Fatalf("delete the record: status %d", status)
	}
	if read, body := s.download(s.api+driver.FilePath+copiedFile, ""); read.StatusCode != http.StatusOK || body != "to do" {
		t.Errorf("the fork's file after the session's deletion: %d %q, want the file", read.StatusCode, body)
	}
	var kept v1.Session
	if s.request("GET", "/v1/sessions/"+forked.ID, "", &kept); kept.ForkedFrom != "" {
		t.Errorf("the fork names the deleted session: %+v", kept)
	}

	// The fork's next turn runs in its sandbox, after the turn that it copied.
	next := tell(t, remote, saying(forked.ID, "go on"))
	if given := s.service.TurnWith(t, string(next.ID)); given.Sandbox != copied {
		t.Errorf("the fork's turn runs in %s, want %s", given.Sandbox, copied)
	} else {
		given.Tell("started", started)
		given.Tell("finished", finished)
	}
	eventually(t, "the fork's turn is recorded", func() bool { return s.recorded(next.ID) })
	if status := s.request("DELETE", "/v1/sessions/"+forked.ID, "", nil); status != http.StatusOK {
		t.Fatalf("end the fork: status %d", status)
	}
	if code := s.refused(http.StatusConflict, "POST", "/v1/sessions/"+forked.ID+"/fork", ""); code != "session_ended" {
		t.Errorf("fork of a session that has ended: %s, want session_ended", code)
	}
}
