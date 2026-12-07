package store_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
)

// A file that no message names yet is taken by the turn of the first message
// that names it, and one that no message named for a while is listed for
// deletion.
func TestFiles(t *testing.T) {
	t.Parallel()
	st := open(t)
	agent := st.agentOf("opencode")
	ada := store.Person{Issuer: "https://idp.example.com", Subject: "ada"}
	file := func(carried bool) uuid.UUID {
		t.Helper()
		id := uuid.New()
		if err := st.CreateFile(ctx, store.File{
			ID: id, AgentID: agent.ID, Name: "notes.txt", MediaType: "text/plain", Size: 5, Carried: carried, Uploader: ada,
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	named, carried, left := file(false), file(true), file(false)

	session, turn, _, err := st.CreateSession(ctx, agent.ID, uuid.New(), nil, 0, nil, ada, "", named, carried)
	if err != nil {
		t.Fatal(err)
	}
	files, err := st.Files(ctx, []uuid.UUID{named, carried, left, uuid.New()})
	if err != nil || len(files) != 3 {
		t.Fatalf("Files = %+v, %v; want the three files", files, err)
	}
	for id, want := range map[uuid.UUID]bool{named: false, carried: true} {
		got := files[id]
		if got.TurnID == nil || *got.TurnID != turn.ID || got.SessionID == nil || *got.SessionID != session.ID ||
			got.SpaceID != agent.Space || got.Uploader != ada || got.Carried != want || got.Name != "notes.txt" {
			t.Errorf("the file that the first turn named = %+v", got)
		}
	}
	if got := files[left]; got.TurnID != nil || got.SessionID != nil {
		t.Errorf("the file that no message names = %+v", got)
	}
	// A file that a turn has taken is not taken again.
	if _, _, err := st.CreateTurn(ctx, uuid.New(), session.ID, nil, ada, "", 0, named); !errors.Is(err, store.ErrFileTaken) {
		t.Errorf("CreateTurn that names a taken file = %v, want ErrFileTaken", err)
	}

	unnamed, err := st.UnnamedFiles(ctx, time.Now().Add(time.Minute), 10)
	if err != nil || len(unnamed) != 1 || unnamed[0] != (store.UnnamedFile{ID: left, SpaceID: agent.Space}) {
		t.Errorf("UnnamedFiles = %+v, %v; want only the file that no message names", unnamed, err)
	}
	if none, err := st.UnnamedFiles(ctx, time.Now().Add(-time.Minute), 10); err != nil || len(none) != 0 {
		t.Errorf("UnnamedFiles a minute ago = %+v, %v; want none", none, err)
	}
	// The record of a file stays while its bytes are not deleted, and the
	// bytes of a file that a message names are not deleted.
	failed := errors.New("the bytes are still there")
	if deleted, err := st.DeleteUnnamedFile(ctx, left, func() error { return failed }); !errors.Is(err, failed) || deleted {
		t.Errorf("DeleteUnnamedFile whose bytes stay = %t, %v; want the error", deleted, err)
	}
	for id, want := range map[uuid.UUID]bool{named: false, left: true} {
		bytesDeleted := false
		deleted, err := st.DeleteUnnamedFile(ctx, id, func() error { bytesDeleted = true; return nil })
		if err != nil || deleted != want || bytesDeleted != want {
			t.Errorf("DeleteUnnamedFile = %t, %v, with its bytes deleted %t; want %t", deleted, err, bytesDeleted, want)
		}
	}
	if _, err := st.File(ctx, left); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("File after its deletion = %v, want ErrNotFound", err)
	}
}
