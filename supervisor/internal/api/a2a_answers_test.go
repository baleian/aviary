package api

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aext/structuredinput"
	"github.com/google/uuid"

	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/events/memory"
	"aviary/supervisor/internal/metrics"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
	"aviary/supervisor/internal/turnrecord"
)

type lostAnnouncement struct{ events.Log }

func (lostAnnouncement) Announce(context.Context, string, uuid.UUID) error {
	return errors.New("announcement lost")
}

func newRecordedTurn(t *testing.T) (context.Context, *store.Store, store.Turn, store.TurnCheckpoint) {
	t.Helper()
	return recordedTurnIn(t, storetest.New(t))
}

func recordedTurnIn(t *testing.T, database string) (context.Context, *store.Store, store.Turn, store.TurnCheckpoint) {
	t.Helper()
	ctx := t.Context()
	st := storetest.Open(t, database)
	provider, err := st.CreateProvider(ctx, store.Provider{Name: "provider", URL: "https://api.example.com/v1"})
	if err != nil {
		t.Fatal(err)
	}
	agent, err := st.CreateAgent(ctx, store.Agent{Name: "agent", Harness: "opencode", Provider: provider.ID, Model: "model"})
	if err != nil {
		t.Fatal(err)
	}
	ctx = context.WithValue(ctx, agentKey{}, agent)
	turn, cp := runningTurn(t, ctx, st)
	return ctx, st, turn, cp
}

func runningTurn(t *testing.T, ctx context.Context, st *store.Store) (store.Turn, store.TurnCheckpoint) {
	t.Helper()
	session, turn, _, err := st.CreateSession(ctx, agentOf(ctx).ID, uuid.New(), nil, 0, nil, store.Person{}, "")
	if err != nil {
		t.Fatal(err)
	}
	if at, err := st.DispatchTurn(ctx, turn.ID); err != nil || at.IsZero() {
		t.Fatal(at, err)
	}
	grant := store.Grant{SessionID: session.ID, Sandbox: session.ID.String(), SandboxUID: uuid.NewString(), ExecutionID: uuid.New()}
	if ok, err := st.SetSandbox(ctx, session.ID, grant.Sandbox, grant.SandboxUID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	saved, err := st.FollowTurn(ctx, turn.ID)
	if err != nil {
		t.Fatal(err)
	}
	writer := uuid.New()
	cp, err := st.ClaimTurnWriter(ctx, saved.Checkpoint, writer)
	if err != nil {
		t.Fatal(err)
	}
	cp, err = st.GrantTurn(ctx, writer, cp, grant, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	turn, err = st.Turn(ctx, turn.ID)
	if err != nil {
		t.Fatal(err)
	}
	return turn, cp
}

func answerHandler(st *store.Store, log events.Log) a2aHandler {
	ev := events.New(log, time.Hour)
	d := driver.New(driver.Config{}, nil, st, ev, metrics.New(nil))
	return a2aHandler{&api{store: st, events: ev, driver: d, watching: newWatching(), responses: newTaskResponses(context.Background())}}
}

func TestSurfaceAnswerTarget(t *testing.T) {
	requests := []turnrecord.Request{{ID: "1"}, {ID: "3", Surface: "mail"}}
	choice, err := structuredinput.NewResponsePart("1", map[string]string{"option": "once"})
	if err != nil {
		t.Fatal(err)
	}
	target := func(surface, id string) *a2a.Part {
		return a2a.NewDataPart(map[string]any{"surface": map[string]any{"id": surface, "request": id}})
	}
	reply := func(parts ...*a2a.Part) *a2a.Message {
		return a2a.NewMessage(a2a.MessageRoleUser, append(parts, a2a.NewTextPart("once"))...)
	}
	action := a2a.NewDataPart([]any{map[string]any{"action": map[string]any{"surfaceId": "other", "name": "send"}}})
	action.MediaType = a2uiType
	for name, message := range map[string]*a2a.Message{
		"missing request":    reply(target("mail", "")),
		"missing surface":    reply(target("", "1")),
		"approval ID":        reply(target("mail", "1")),
		"wrong surface":      reply(target("other", "3")),
		"two surfaces":       reply(target("mail", "3"), target("other", "4")),
		"also an approval":   reply(choice, target("mail", "3")),
		"conflicting action": reply(target("mail", "3"), action),
	} {
		if got := addressed(requests, message); got != nil {
			t.Errorf("%s addressed request %s", name, got.ID)
		}
	}
	// A renderer may send only text and the data it edited. Even an
	// exact approval option must not approve a tool on its behalf.
	text := reply()
	text.Metadata = map[string]any{"a2uiRendererCapabilities": map[string]any{}}
	if got := addressed(requests, text); got != nil {
		t.Errorf("renderer text addressed request %s", got.ID)
	}
	edits := map[string]any{"mail": map[string]any{}}
	text.Metadata[a2uiData] = map[string]any{"surfaces": edits}
	if got := addressed(requests, text); got != &requests[1] {
		t.Errorf("text with edits addressed %+v", got)
	}
	edits["other"] = map[string]any{}
	if got := addressed(requests, text); got != nil {
		t.Errorf("ambiguous edits addressed request %s", got.ID)
	}
}

func TestRecordedAnswer(t *testing.T) {
	ctx, st, turn, cp := newRecordedTurn(t)
	writer := cp.WriterID
	record := turnrecord.New()
	var seq uint64
	push := func(kind, body string) {
		t.Helper()
		seq++
		delta, err := record.Add(seq, kind, body)
		if err != nil {
			t.Fatal(err)
		}
		if delta.Request == nil {
			return
		}
		items, err := record.ChangedItems()
		if err != nil {
			t.Fatal(err)
		}
		cp, _, err = st.SaveTurnRequest(ctx, writer, cp, store.TurnProgress{Through: seq, LastOutput: seq, GeneratedBytes: int64(seq), Digest: [32]byte{byte(seq)}, Items: items}, *delta.Request)
		if err != nil {
			t.Fatal(err)
		}
		record.MarkSaved()
	}
	push("approval.requested", `{"id":"1","options":[{"id":"once"}]}`)
	push("approval.requested", `{"id":"2","options":[{"id":"once"}]}`)
	push("surface.update", `{"id":"form","message":{}}`)
	push("surface.waiting", `{"id":"form","request":"3"}`)
	log := &observedLog{Log: lostAnnouncement{memory.New()}}
	h := answerHandler(st, log)
	task := &a2a.Task{ID: a2a.TaskID(turn.ID.String()), ContextID: turn.SessionID.String()}
	send := func(message *a2a.Message) error {
		t.Helper()
		_, again, err := h.answer(ctx, message)
		if again != nil {
			t.Fatal("unexpected retry", again)
		}
		return err
	}
	text := func(value string) *a2a.Message {
		return a2a.NewMessageForTask(a2a.MessageRoleUser, task, a2a.NewTextPart(value))
	}
	msg := text("once")
	h.callers.People = &auth.People{}
	if err := send(msg); !errors.Is(err, errNotOwnContext) {
		t.Fatal(err)
	}
	h.callers.People = nil
	if _, again, err := h.answer(ctx, text("unknown")); err != nil || again == nil {
		t.Fatal(again, err)
	}
	part, err := structuredinput.NewResponsePart("2", map[string]string{"option": "once"})
	if err != nil {
		t.Fatal(err)
	}
	chosen := a2a.NewMessageForTask(a2a.MessageRoleUser, task, part)
	chosen.Extensions = []string{structuredinput.URI}
	// Acceptance can race the stream read without changing its tail.
	log.tail = func() {
		if err := send(chosen); err != nil {
			t.Fatal(err)
		}
	}
	_, view, err := h.snapshot(ctx, turn, nil)
	if err != nil {
		t.Fatal(err)
	}
	if waiting := waitingIn(view.record); len(waiting) != 2 || waiting[0].ID != "1" || waiting[1].ID != "3" || len(shown(view).Surfaces) != 1 {
		t.Fatal(waiting)
	}
	log.tail = nil
	if err := send(chosen); err != nil {
		t.Fatal(err)
	}
	changed := text("once")
	changed.ID = chosen.ID
	if err := send(changed); err == nil {
		t.Fatal("accepted a different message for the same ID")
	}
	action := func(id string) *a2a.Message {
		p := a2a.NewDataPart([]any{map[string]any{"action": map[string]any{"name": "submit", "surfaceId": id}}})
		p.MediaType = a2uiType
		return a2a.NewMessageForTask(a2a.MessageRoleUser, task, p, a2a.NewTextPart("once"))
	}
	if err := send(action("other")); err == nil {
		t.Fatal("an unknown surface answered the first question")
	}
	if err := send(action("form")); err != nil {
		t.Fatal(err)
	}
	open, err := st.OpenTurnRequests(ctx, turn.ID)
	if err != nil || len(open) != 3 || !open[0].Waiting() || open[1].AnswerMessageID != chosen.ID || !open[2].Pending() {
		t.Fatal(open, err)
	}
	if err := send(msg); err != nil {
		t.Fatal(err)
	}
	if err := send(msg); err != nil {
		t.Fatal(err)
	}
	savedRecord, err := storetest.ReadRecord(ctx, st, turn.ID)
	if err != nil || savedRecord.Checkpoint.Revision() != cp.Revision()+3 || savedRecord.Clock.Waiting != nil || len(savedRecord.Items) != 3 || savedRecord.Requests[0].AnswerMessageID != msg.ID {
		t.Fatal(savedRecord, err)
	}
	if batch, err := log.Read(ctx, turn.ID, "", 0); err != nil || len(batch) != 0 {
		t.Fatal("also wrote the log", batch, err)
	}
	if _, err := st.FinishTurnRecord(ctx, writer, savedRecord.Checkpoint, nil, store.Outcome{Failure: store.Failure{Reason: store.FailureRunner, Message: "lost"}}); err != nil {
		t.Fatal(err)
	}
	if err := send(msg); !errors.Is(err, errTaskEnded) {
		t.Fatal(err)
	}
}

func TestPendingRequestBudget(t *testing.T) {
	ctx, st, turn, cp := newRecordedTurn(t)
	record := turnrecord.New()
	delta, err := record.Add(1, "approval.requested", `{"id":"1","options":[{"id":"once"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	items, err := record.ChangedItems()
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = st.SaveTurnRequest(ctx, cp.WriterID, cp, store.TurnProgress{Through: 1, LastOutput: 1, GeneratedBytes: 1, Digest: [32]byte{1}, Items: items}, *delta.Request)
	if err != nil {
		t.Fatal(err)
	}
	query := store.HistoryQuery{Before: turn.Seq + 1, Limit: 1, Admit: func(n int) error {
		if n != 1 {
			t.Fatalf("charged %d cards", n)
		}
		return errTaskBusy
	}}
	if _, err = st.History(ctx, turn.SessionID, query); !errors.Is(err, errTaskBusy) {
		t.Fatalf("status-only page loaded a request beyond its budget: %v", err)
	}
}
