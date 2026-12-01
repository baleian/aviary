package api

import (
	"context"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	"aviary/supervisor/events"
	memorylog "aviary/supervisor/events/memory"
	"aviary/supervisor/store"
	memorystore "aviary/supervisor/store/memory"
)

// impatient is an event log whose readers wait for a moment only, as if the
// time for which a stream stays silent had passed.
type impatient struct {
	events.Log
}

func (l impatient) Read(ctx context.Context, turnID uuid.UUID, after string, wait time.Duration) ([]events.Event, error) {
	return l.Log.Read(ctx, turnID, after, min(wait, 10*time.Millisecond))
}

// streaming returns a handler on a store and an event log in memory, and a
// queued turn of a session there.
func streaming(t *testing.T) (a2aHandler, store.Turn) {
	t.Helper()
	ctx, st := t.Context(), memorystore.New()
	project, err := st.CreateProject(ctx, store.Project{Slug: "project"})
	if err != nil {
		t.Fatal(err)
	}
	provider, err := st.CreateProvider(ctx, store.Provider{ID: uuid.New(), ProjectID: project.ID, Name: "models", URL: "https://models.example.com/v1/"})
	if err != nil {
		t.Fatal(err)
	}
	agent, err := st.CreateAgent(ctx, project.ID, store.Agent{Slug: "agent", Harness: "opencode", Model: store.Model{Provider: provider.ID, Name: "a-model"}})
	if err != nil {
		t.Fatal(err)
	}
	session, err := st.CreateSession(ctx, agent.ID, uuid.Nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	turn, _, err := st.CreateTurn(ctx, session.ID, uuid.Nil, store.Message{ID: "m1", Text: "hello"}, 1)
	if err != nil {
		t.Fatal(err)
	}
	return a2aHandler{&api{store: st, events: events.New(impatient{memorylog.New()}), closing: ctx.Done()}}, turn
}

// The stream of a turn that has ended by the time the stream begins is the
// turn's task alone.
func TestStreamOfATurnThatHasEnded(t *testing.T) {
	t.Parallel()
	h, turn := streaming(t)
	if _, _, err := h.store.CancelTurn(t.Context(), turn.ID); err != nil {
		t.Fatal(err)
	}
	var sent []a2a.Event
	h.stream(t.Context(), turn, nil, func(event a2a.Event, err error) bool {
		if err != nil {
			t.Error(err)
		}
		sent = append(sent, event)
		return true
	})
	if len(sent) != 1 {
		t.Fatalf("the stream sent %d events, want the task alone: %+v", len(sent), sent)
	}
	if task, isTask := sent[0].(*a2a.Task); !isTask || task.Status.State != a2a.TaskStateCanceled || len(task.History) != 1 {
		t.Errorf("the stream sent %+v, want the cancelled task", sent[0])
	}
}

// A turn can end without its last event, as when the event log loses it. Its
// stream then ends with the status that the turn has.
func TestStreamOfATurnThatEndsWithoutItsLastEvent(t *testing.T) {
	t.Parallel()
	h, turn := streaming(t)
	sent, over := make(chan a2a.Event, 4), make(chan struct{})
	go func() {
		defer close(over)
		h.stream(t.Context(), turn, nil, func(event a2a.Event, err error) bool {
			if err != nil {
				t.Error(err)
			}
			sent <- event
			return true
		})
	}()
	next := func() a2a.Event {
		t.Helper()
		select {
		case event := <-sent:
			return event
		case <-time.After(5 * time.Second):
			t.Fatal("the stream is silent")
		}
		return nil
	}
	if task, isTask := next().(*a2a.Task); !isTask || task.Status.State != a2a.TaskStateSubmitted {
		t.Fatalf("the stream began with %+v, want the submitted task", task)
	}
	// The store ends the turn, and nothing writes its last event.
	if _, _, err := h.store.CancelTurn(t.Context(), turn.ID); err != nil {
		t.Fatal(err)
	}
	if last, isStatus := next().(*a2a.TaskStatusUpdateEvent); !isStatus || last.Status.State != a2a.TaskStateCanceled ||
		string(last.TaskID) != turn.ID.String() || last.ContextID != turn.SessionID.String() {
		t.Errorf("the stream went on with %+v, want the status of the cancelled task", last)
	}
	select {
	case <-over:
	case <-time.After(5 * time.Second):
		t.Fatal("the stream did not end")
	}
	if len(sent) != 0 {
		t.Errorf("the stream sent %+v after the last status", <-sent)
	}
}

// A stream sends nothing more once its reader is gone.
func TestStreamWhoseReaderIsGone(t *testing.T) {
	t.Parallel()
	h, turn := streaming(t)
	sent := 0
	h.stream(t.Context(), turn, nil, func(a2a.Event, error) bool {
		sent++
		return false
	})
	if sent != 1 {
		t.Errorf("the stream sent %d events to a reader that left at the first", sent)
	}
}
