package app

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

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
	text := "read " + file.ID + " at " + file.URL
	message := naming("", text, file.URL)
	message.Metadata = map[string]any{"original": file.ID}
	sent := tell(t, remote, message)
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

	if status := s.request("PUT", "/v1/sessions/"+sent.ContextID, `{"title": "Notes"}`, nil); status != http.StatusOK {
		t.Fatalf("title the session: status %d", status)
	}
	// The fork waits for another operation on the session's sandbox to end,
	// as when the sandbox is put to sleep to make room.
	s.service.Operate(given.Sandbox, 2)
	var forked v1.Session
	if status := s.request("POST", fork, "", &forked); status != http.StatusCreated || forked.ForkedFrom != sent.ContextID ||
		forked.ID == sent.ContextID || forked.Title != "Notes" || forked.Sandbox != "asleep" || forked.LastTurn == nil ||
		forked.LastTurn.Seq != 1 {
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
	if len(turns.Turns) != 1 || turns.Turns[0].ID == string(sent.ID) || turns.Turns[0].State != "completed" {
		t.Fatalf("turns of the fork = %+v, want a copy of the completed turn", turns.Turns)
	}
	var read a2a.Message
	if err := json.Unmarshal(turns.Turns[0].Message, &read); err != nil || len(read.Parts) != 2 {
		t.Fatalf("forked message = %s, %v", turns.Turns[0].Message, err)
	}
	if read.Parts[0].Text() != text || read.Metadata["original"] != file.ID {
		t.Errorf("fork changed the text or metadata: %s", turns.Turns[0].Message)
	}
	address, ok := read.Parts[1].Content.(a2a.URL)
	copiedFile, found := driver.FileOf(string(address))
	if !ok || !found || copiedFile.String() == file.ID || string(address) != s.api+driver.FilePath+copiedFile.String() ||
		read.Parts[1].Filename != file.Name {
		t.Fatalf("forked attachment = %+v, want a copy of %s", read.Parts[1], file.Name)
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
	if read, body := s.download(string(address), ""); read.StatusCode != http.StatusOK || body != "to do" {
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
	if code := s.refused(http.StatusConflict, "POST", "/v1/sessions/"+forked.ID+"/fork", ""); code != "no_snapshot" {
		t.Errorf("fork of a session that has ended without its snapshot kept: %s, want no_snapshot", code)
	}
}

// A fork waits for room for its sandbox while the idle sandbox that makes
// room is busy for a moment, as while another Supervisor puts it to sleep.
func TestForkWaitsForRoom(t *testing.T) {
	t.Parallel()
	// Allow a second attempt even if the first sleep reservation takes
	// longer than the short sweep used by the other integration tests.
	s := install(t, func(c *driver.Config) { c.Sweep = time.Second }).supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON)
	finish := func(text string) (*a2a.Task, string) {
		sent := tell(t, remote, saying("", text))
		given := s.service.TurnWith(t, string(sent.ID))
		given.Tell("started", started)
		given.Tell("finished", finished)
		eventually(t, "the turn is recorded", func() bool { return s.recorded(sent.ID) })
		return sent, given.Sandbox
	}
	source, _ := finish("one")
	_, other := finish("two")
	// Both sandboxes are awake, and the workers have room for one.
	s.service.Room(1)
	s.service.Operate(other, 1)
	var forked v1.Session
	if status := s.request("POST", "/v1/sessions/"+source.ContextID+"/fork", "", &forked); status != http.StatusCreated {
		t.Fatalf("fork: status %d, %+v", status, forked)
	}
	if s.service.State(other) != sandbox.Asleep {
		t.Errorf("the other sandbox is %s, want it put to sleep to make room", s.service.State(other))
	}
}

// ended runs a turn in a new session of the agent and ends the session. It
// returns the session as the end returns it, and the session's sandbox.
func (s *supervisor) ended(agent string) (v1.Session, string) {
	s.t.Helper()
	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON)
	sent := tell(s.t, remote, saying("", "hello"))
	given := s.service.TurnWith(s.t, string(sent.ID))
	given.Tell("started", started)
	given.Tell("finished", finished)
	eventually(s.t, "the turn is recorded", func() bool { return s.recorded(sent.ID) })
	var session v1.Session
	if status := s.request("DELETE", "/v1/sessions/"+sent.ContextID, "", &session); status != http.StatusOK {
		s.t.Fatalf("end: status %d", status)
	}
	return session, given.Sandbox
}

// An ended session's snapshot is kept, from which the session forks. The
// snapshot goes with the session's record, and with its agent.
func TestForkAnEndedSession(t *testing.T) {
	t.Parallel()
	s := install(t, func(config *driver.Config) { config.SnapshotRetention = time.Hour }).supervisor()
	agent := s.agent()
	session, made := s.ended(agent)
	if session.Sandbox != "" || session.SnapshotUntil == nil || time.Until(*session.SnapshotUntil) < 50*time.Minute {
		t.Errorf("ended session = %+v, want its sandbox gone and its snapshot kept for an hour", session)
	}
	// The snapshot is tagged by the name of the sandbox, where it was.
	if s.service.State(made) != "" || s.service.Tags()[made] != made {
		t.Errorf("after the end, the sandbox is %q and the tags are %v; want the sandbox gone and its snapshot tagged", s.service.State(made), s.service.Tags())
	}
	long := `{"title": "` + strings.Repeat("a", 201) + `"}`
	if code := s.refused(http.StatusBadRequest, "POST", "/v1/sessions/"+session.ID+"/fork", long); code != "invalid_request" {
		t.Errorf("fork with a title of 201 characters: %s, want invalid_request", code)
	}
	var forked v1.Session
	if status := s.request("POST", "/v1/sessions/"+session.ID+"/fork", `{"title": "(fork) Moved"}`, &forked); status != http.StatusCreated ||
		forked.ForkedFrom != session.ID || forked.Title != "(fork) Moved" || forked.EndedAt != nil || forked.SnapshotUntil != nil {
		t.Fatalf("fork of the ended session = %d, %+v", status, forked)
	}
	copied := sandbox.ID(sandbox.AtespaceOf(made), uuid.MustParse(forked.ID))
	if s.service.From(copied) != made || s.service.Woken(copied) != 1 || len(s.service.Tags()) != 1 {
		t.Errorf("the fork's sandbox is from %q and was woken %d times; tags %v; want it from the kept snapshot, which stays",
			s.service.From(copied), s.service.Woken(copied), s.service.Tags())
	}
	if status := s.request("DELETE", "/v1/sessions/"+session.ID+"/record", "", nil); status != http.StatusNoContent {
		t.Fatalf("delete the record: status %d", status)
	}
	s.refused(http.StatusNotFound, "GET", "/v1/sessions/"+session.ID, "")
	s.refused(http.StatusNotFound, "POST", "/v1/sessions/"+session.ID+"/fork", "{}")
	eventually(t, "the deleted session's snapshot is removed", func() bool {
		return len(s.service.Tags()) == 0
	})
	// Keeping the snapshot of a session that ends waits for another operation
	// on its sandbox to end.
	s.service.Operate(copied, 2)
	var done v1.Session
	if status := s.request("DELETE", "/v1/sessions/"+forked.ID, "", &done); status != http.StatusOK || done.SnapshotUntil == nil {
		t.Errorf("end the fork while its sandbox is busy: status %d, %+v; want its snapshot kept", status, done)
	}

	other := s.agent()
	session, made = s.ended(other)
	if status := s.request("DELETE", "/v1/agents/"+other, "", nil); status != http.StatusNoContent {
		t.Fatalf("delete the agent: status %d", status)
	}
	eventually(t, "the snapshot of the deleted agent's session goes", func() bool {
		var read v1.Session
		s.request("GET", "/v1/sessions/"+session.ID, "", &read)
		_, tagged := s.service.Tags()[made]
		return read.SnapshotUntil == nil && !tagged
	})
}

// A kept snapshot goes once its time is up, and the session no longer forks.
func TestKeptSnapshotsExpire(t *testing.T) {
	t.Parallel()
	s := install(t, func(config *driver.Config) { config.SnapshotRetention = 100 * time.Millisecond }).supervisor()
	session, _ := s.ended(s.agent())
	eventually(t, "the snapshot goes", func() bool {
		var read v1.Session
		s.request("GET", "/v1/sessions/"+session.ID, "", &read)
		return read.SnapshotUntil == nil && len(s.service.Tags()) == 0
	})
	if code := s.refused(http.StatusConflict, "POST", "/v1/sessions/"+session.ID+"/fork", ""); code != "no_snapshot" {
		t.Errorf("fork of a session whose snapshot is gone: %s, want no_snapshot", code)
	}
}
