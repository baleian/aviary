package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/events/eventstest"
	"aviary/supervisor/internal/events/memory"
	"aviary/supervisor/internal/events/resp"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
	"aviary/supervisor/internal/turnrecord"
)

type observedLog struct {
	events.Log
	beforeTail func()
	tail       func()
	reads      int
	batches    int
}

func (l *observedLog) Tail(ctx context.Context, id uuid.UUID) (string, error) {
	if l.beforeTail != nil {
		l.beforeTail()
	}
	last, err := l.Log.Tail(ctx, id)
	if l.tail != nil {
		l.tail()
	}
	return last, err
}

func (l *observedLog) ReadTails(ctx context.Context, after map[uuid.UUID]uint64, maxBytes int) (map[uuid.UUID]events.Tail, error) {
	l.batches++
	if l.beforeTail != nil {
		l.beforeTail()
	}
	tails, err := events.New(l.Log, time.Hour).ReadTails(ctx, after, maxBytes)
	if l.tail != nil {
		l.tail()
	}
	return tails, err
}

func (l *observedLog) Read(ctx context.Context, id uuid.UUID, after string, wait time.Duration) ([]events.Event, error) {
	l.reads++
	batch, err := l.Log.Read(ctx, id, after, wait)
	if len(batch) > 2 {
		batch = batch[:2]
	}
	return batch, err
}

func TestTurnReadCheckpointInFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		log := memory.New()
		h := api{events: events.New(log, time.Minute)}
		id, writer := uuid.New(), uuid.New()
		if ok, err := log.Follow(ctx, id, writer, time.Minute); err != nil || !ok {
			t.Fatal(ok, err)
		}
		go func() {
			for seq := uint64(1); seq <= 3; seq++ {
				time.Sleep(10 * time.Millisecond)
				out := events.Output{Seq: seq, Prev: seq - 1, Type: "tool.call", PrevSaved: true}
				if err := h.events.Publish(ctx, id, writer, out); err != nil {
					t.Error(err)
					return
				}
			}
		}()
		start := time.Now()
		var seen int
		err := h.through(ctx, id, 0, events.Tail{Through: 4}, 50*time.Millisecond, func(events.Event) error {
			seen++
			return nil
		})
		if !errors.Is(err, events.ErrGap) || seen != 3 || time.Since(start) != 50*time.Millisecond {
			t.Fatalf("read %d events in %s: %v", seen, time.Since(start), err)
		}
	})
}

// messageProgress has the message go on with the text after what is saved.
func messageProgress(last uint64, before, text string) store.TurnProgress {
	event := func(text string) string {
		data, _ := json.Marshal(map[string]string{"type": "message", "text": text})
		return string(data)
	}
	return store.TurnProgress{Through: last + 1, LastOutput: last, GeneratedBytes: int64(last + 1), Digest: [32]byte{byte(last)},
		Items: []turnrecord.Change{storetest.Change(1, event(before), event(text))}}
}

// shown returns the turn as a page of turns has it.
func shown(v *turnView) v1.Turn {
	t := turnShown(v.turn)
	page := itemPage(store.Card{Turn: v.turn, Items: v.items, Waiting: waitingIn(v.record)})
	t.Items, t.Sources, t.Excerpts = page.Items, page.Sources, page.Excerpts
	t.Surfaces, t.SurfaceRequests = page.Surfaces, page.SurfaceRequests
	return t
}

func sourceOf(turn store.Turn, end int) v1.Excerpt {
	return v1.Excerpt{TurnID: turn.ID.String(), Item: 1, Body: v1.Body{At: "/text", ID: "1.said", End: int64(end)}}
}

func TestTurnReadBounded(t *testing.T) {
	t.Run("memory", func(t *testing.T) { checkTurnRead(t, memory.New()) })
	for _, scheme := range []string{"redis", "valkey"} {
		t.Run(scheme, func(t *testing.T) {
			log, err := resp.Open(eventstest.URL(t, scheme))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(log.Close)
			checkTurnRead(t, log)
		})
	}
}

func checkTurnRead(t *testing.T, backend events.Log) {
	ctx, st, turn, cp := newRecordedTurn(t)
	log := &observedLog{Log: backend}
	h := a2aHandler{&api{store: st, events: events.New(log, time.Second)}}
	writer := cp.WriterID
	if ok, err := h.events.Follow(ctx, turn.ID, writer, time.Minute); err != nil || !ok {
		t.Fatal(ok, err)
	}
	prefix := strings.Repeat("A", 1024)
	cp, err := st.SaveTurnCheckpoint(ctx, writer, cp, messageProgress(2, "", prefix))
	if err != nil {
		t.Fatal(err)
	}
	add := func(prev, seq uint64, text string) {
		t.Helper()
		if err := h.events.Publish(ctx, turn.ID, writer, events.Output{Seq: seq, Prev: prev, PrevSaved: prev <= cp.LastOutputSeq, Type: "message.delta", Data: `{"text":"` + text + `"}`}); err != nil {
			t.Fatal(err)
		}
	}
	add(2, 5, "B")
	add(5, 7, "C")
	add(7, 11, "D")
	cards, err := st.Cards(ctx, turn.SessionID, 10, 1, nil)
	if err != nil || len(cards) != 1 || !h.liveCard(ctx, &cards[0]) || len(cards[0].Items) != 1 || !strings.Contains(string(cards[0].Items[0].Item), prefix+"BCD") || itemPage(cards[0]).Sources[0] != sourceOf(turn, len(prefix)) {
		t.Fatal("session preview lost live output or moved the saved end", err)
	}
	log.reads = 0
	log.tail = func() { add(11, 13, "E") }
	check := func(want string, position uint64, confirmed int) {
		t.Helper()
		task, view, err := h.snapshot(ctx, turn, nil)
		if err != nil {
			t.Fatal(err)
		}
		shown := shown(view)
		if view.output != position || shown.Incomplete || len(shown.Items) != 1 || len(task.Artifacts) != 1 || task.Artifacts[0].Parts[0].Text() != want {
			t.Fatalf("got %#v, %#v at %d, want %q", shown, task, view.output, want)
		}
		source := sourceOf(turn, confirmed)
		if len(shown.Sources) != 1 || shown.Sources[0] != source || task.Artifacts[0].Parts[0].Metadata["aviarySource"] != source {
			t.Fatalf("confirmed %d bytes, sources %v and %v", confirmed, shown.Sources, task.Artifacts[0].Parts[0].Metadata)
		}
		var got struct{ Text string }
		if json.Unmarshal(shown.Items[0], &got) != nil || got.Text != want {
			t.Fatalf("session item %s, want %q", shown.Items[0], want)
		}
	}
	check(prefix+"BCD", 11, len(prefix))
	if log.reads != 2 {
		t.Fatal(log.reads)
	}
	log.tail = nil
	check(prefix+"BCDE", 13, len(prefix))
	eventstest.WaitEmpty(t, log, turn.ID)
	check(prefix, 2, len(prefix))
	// A missed publication is a hole until the checkpoint catches up.
	if err := h.events.Publish(ctx, turn.ID, writer, events.Output{Seq: 13, Prev: 11, PrevSaved: true, Type: "message.delta", Data: `{"text":"E"}`}); err != nil {
		t.Fatal(err)
	}
	check(prefix, 2, len(prefix))
	cp, err = st.SaveTurnCheckpoint(ctx, writer, cp, messageProgress(11, prefix, "BCD"))
	if err != nil {
		t.Fatal(err)
	}
	check(prefix+"BCDE", 13, len(prefix)+3)
	log.tail = func() { t.Fatal("ended turn touched the stream") }
	final := messageProgress(13, prefix+"BCD", "E")
	if _, err := st.FinishTurnRecord(ctx, writer, cp, &final, store.Outcome{StopReason: "end_turn"}); err != nil {
		t.Fatal(err)
	}
	check(prefix+"BCDE", 13, len(prefix)+4)
}

// A tool that comes with a long value while a page is read is on the page, and
// so is where the value is.
func TestBodiesDuringHistoryRead(t *testing.T) {
	ctx, st, turn, cp := newRecordedTurn(t)
	log := &observedLog{Log: memory.New()}
	h := api{store: st, events: events.New(log, time.Minute)}
	if ok, err := h.events.Follow(ctx, turn.ID, cp.WriterID, time.Minute); err != nil || !ok {
		t.Fatal(ok, err)
	}
	cards, err := st.Cards(ctx, turn.SessionID, 2, 1, nil)
	if err != nil || len(cards) != 1 {
		t.Fatal("initial card", err)
	}

	// The page has been read, but its live suffix has not.
	log.beforeTail = func() {
		log.beforeTail = nil
		tool := `{"id":"draw","type":"tool_call","output":"xxx","bodies":[{"at":"/output","body":"2","end":9000}]}`
		progress := store.TurnProgress{Through: 3, LastOutput: 3, GeneratedBytes: 10000, Items: []turnrecord.Change{storetest.Change(1, tool)},
			Bodies: []turnrecord.Body{{ID: "2", Data: []byte(strings.Repeat("x", 9000))}}}
		if _, err := st.SaveTurnCheckpoint(ctx, cp.WriterID, cp, progress); err != nil {
			t.Fatal(err)
		}
		if err := h.events.Publish(ctx, turn.ID, cp.WriterID, events.Output{Seq: 3, Type: "tool.call", Data: strings.Replace(tool, `"type":"tool_call",`, "", 1)}); err != nil {
			t.Fatal(err)
		}
	}
	page, err := h.readHistory(ctx, turn.SessionID, store.HistoryQuery{Before: 2, Limit: 1, Items: true, Details: true})
	if err != nil {
		t.Fatal(err)
	}
	if !h.liveCard(ctx, &cards[0]) {
		t.Fatal("the page did not go on")
	}
	want := v1.Excerpt{TurnID: turn.ID.String(), Item: 1, Body: v1.Body{At: "/output", ID: "2", End: 9000}}
	for name, items := range map[string][]turnrecord.Item{"task": page.active[turn.ID].items, "card": cards[0].Items} {
		if len(items) != 1 || string(items[0].Item) != `{"id":"draw","output":"xxx","type":"tool_call"}` {
			t.Fatalf("the %s has %+v", name, items)
		}
		if excerpts, _ := items[0].Excerpts(turn.ID.String()); len(excerpts) != 1 || excerpts[0] != want {
			t.Fatalf("the %s has the excerpts %+v", name, excerpts)
		}
	}
}

func TestTurnReadSubscription(t *testing.T) {
	const missing, behind = "missing suffix", "log without what comes next"
	for _, tc := range []string{"missed final notice", missing, behind} {
		t.Run(tc, func(t *testing.T) {
			ctx, st, turn, cp := newRecordedTurn(t)
			ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			h := a2aHandler{&api{store: st, events: events.New(memory.New(), time.Minute), watching: newWatching()}}
			writer := cp.WriterID
			if ok, err := h.events.Follow(ctx, turn.ID, writer, time.Minute); err != nil || !ok {
				t.Fatal(ok, err)
			}
			if err := h.events.Publish(ctx, turn.ID, writer, events.Output{Seq: 2, Type: "message.delta", Data: `{"text":"A"}`}); err != nil {
				t.Fatal(err)
			}
			var got string
			var last a2a.TaskState
			var lost error
			h.stream(ctx, turn, nil, nil, func(event a2a.Event, err error) bool {
				if err != nil {
					lost = err
					return false
				}
				switch e := event.(type) {
				case *a2a.Task:
					got = e.Artifacts[0].Parts[0].Text()
					final := messageProgress(5, "", "ABC")
					if _, err := st.FinishTurnRecord(ctx, writer, cp, &final, store.Outcome{StopReason: "end_turn"}); err != nil {
						t.Fatal(err)
					}
					suffix := []events.Output{{Seq: 5, Prev: 2, Type: "message.delta", Data: `{"text":"BC"}`}}
					switch tc {
					case missing:
						suffix = nil
					case behind:
						suffix = []events.Output{
							{Seq: 4, Prev: 2, Type: "message.delta", Data: `{"text":"B"}`},
							{Seq: 5, Prev: 4, Type: "message.delta", Data: `{"text":"C"}`, Keep: 5},
						}
					}
					for _, out := range suffix {
						if err := h.events.Publish(ctx, turn.ID, writer, out); err != nil {
							t.Fatal(err)
						}
					}
					// No final stream entry. The database changes while the
					// subscriber is still sending the first snapshot.
					h.watching.note(store.Change{Kind: store.KindSession, ID: turn.SessionID})
				case *a2a.TaskArtifactUpdateEvent:
					if !e.Append {
						t.Fatal("replaced prefix")
					}
					got += e.Artifact.Parts[0].Text()
				case *a2a.TaskStatusUpdateEvent:
					last = e.Status.State
				}
				return true
			})
			if tc == missing || tc == behind {
				if !errors.Is(lost, events.ErrGap) || last == a2a.TaskStateCompleted || got != "A" {
					t.Fatal(got, last, lost)
				}
			} else if lost != nil || last != a2a.TaskStateCompleted || got != "ABC" {
				t.Fatal(got, last, lost)
			}
			task, _, err := h.snapshot(ctx, turn, nil)
			if err != nil || task.Status.State != a2a.TaskStateCompleted || task.Artifacts[0].Parts[0].Text() != "ABC" {
				t.Fatal(task, err)
			}
			if len(h.watching.turns) != 0 {
				t.Fatal("subscriber leaked")
			}
		})
	}
}

// The next page of the longest waiting goes on from the time by which this one
// placed its last session, even if an answer has just ended the wait.
func TestListedWaitingSince(t *testing.T) {
	ctx, st, turn, _ := newRecordedTurn(t)
	session, err := st.Session(ctx, turn.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	session.WaitingSince = new(time.Now())
	shown, err := (&api{store: st}).sessionsShown(ctx, session)
	if err != nil || shown[0].WaitingTurnID != "" || shown[0].WaitingSince != session.WaitingSince {
		t.Fatalf("%+v, %v", shown, err)
	}
}

func TestTurnReadStop(t *testing.T) {
	ctx, st, turn, cp := newRecordedTurn(t)
	h := a2aHandler{&api{store: st, events: events.New(memory.New(), time.Minute), watching: newWatching()}}
	r := turnrecord.New()
	delta, err := r.Add(1, "approval.requested", `{"id":"1","options":[{"id":"once"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	items, err := r.ChangedItems()
	if err != nil {
		t.Fatal(err)
	}
	cp, _, err = st.SaveTurnRequest(ctx, cp.WriterID, cp, store.TurnProgress{Through: 1, LastOutput: 1, GeneratedBytes: 1, Items: items}, *delta.Request)
	if err != nil {
		t.Fatal(err)
	}
	check := func(execution string, state a2a.TaskState) {
		t.Helper()
		task, view, err := h.snapshot(ctx, turn, nil)
		if err != nil {
			t.Fatal(err)
		}
		shown := shown(view)
		waiting := state == a2a.TaskStateInputRequired
		if shown.Execution != execution || shown.Waiting != waiting || task.Status.State != state {
			t.Fatal(shown, task.Status)
		}
		if waiting && !task.Status.Timestamp.Equal(view.turn.WaitingSince.Truncate(time.Millisecond)) {
			t.Fatal(task.Status.Timestamp)
		}
		metadata, err := recorded(view.turn, named{}, view.items, waitingIn(view.record), true, taskContent{})
		if err != nil {
			t.Fatal(err)
		}
		record := metadata[activityExtension].(map[string]any)
		if (record["approvals"] != nil) != waiting || execution != "" && record["execution"] != execution {
			t.Fatal(record)
		}
		latest, err := st.LastTurns(ctx, []uuid.UUID{turn.SessionID})
		last := latest[turn.SessionID]
		if err != nil || (last.WaitingTurnID != nil) != waiting || (last.SessionWaitsSince != nil) != waiting {
			t.Fatal(latest, err)
		}
		list, err := st.Sessions(ctx, []uuid.UUID{agentOf(ctx).ID}, store.Listing{Statuses: []string{"waiting"}, Limit: 1})
		if err != nil || (len(list) > 0) != waiting {
			t.Fatal(list, err)
		}
	}
	check("", a2a.TaskStateInputRequired)
	if _, _, err := st.CreateTurn(ctx, uuid.New(), turn.SessionID, nil, store.Person{}, "", 0); err != nil {
		t.Fatal(err)
	}
	check("", a2a.TaskStateInputRequired)
	cp, err = st.RequestStop(ctx, cp, store.StopDecision{Failure: store.Failure{Reason: store.FailureRunner, Message: "lost contact"}, ControlSeq: 1, Deadline: time.Now().Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	check(v1.ExecutionStopping, a2a.TaskStateWorking)
	if err := st.QuarantineTurn(ctx, cp); err != nil {
		t.Fatal(err)
	}
	check(v1.ExecutionQuarantined, a2a.TaskStateWorking)
	if task, err := h.await(ctx, turn, true, nil); err != nil || task.Status.State != a2a.TaskStateWorking {
		t.Fatal(task, err)
	}
}

func TestTurnReadOutcome(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		state             string
		granted, unknown  bool
		execution, notice string
	}{
		{store.TurnFailed, false, false, v1.ExecutionNotGranted, "before execution"},
		{store.TurnFailed, true, false, v1.ExecutionGranted, "execution was authorized"},
		{store.TurnCancelled, true, true, v1.ExecutionUnknown, "Check whether external actions"},
		{store.TurnFailed, true, true, v1.ExecutionUnknown, "Check whether external actions"},
	} {
		turn := store.Turn{ID: uuid.New(), State: tc.state, EndedAt: &now, OutcomeUnknown: tc.unknown, RecordIncomplete: true, Failure: &store.Failure{Reason: store.FailureRunner, Message: "disconnected"}}
		if tc.granted {
			turn.ExecutionID = uuid.New()
		}
		task, err := taskOf(t.Context(), &turnView{turn: turn}, named{}, nil, true, nil)
		if err != nil {
			t.Fatal(err)
		}
		if shown := turnShown(turn); shown.Execution != tc.execution || !shown.Incomplete {
			t.Fatal(shown)
		}
		if task.Status.Message == nil || !strings.Contains(task.Status.Message.Parts[0].Text(), tc.notice) {
			t.Fatal(task.Status)
		}
		_, data := lastOf(turn, "")
		var final v1.Turn
		if json.Unmarshal([]byte(data), &final) != nil || final.Execution != tc.execution || !final.Incomplete {
			t.Fatal(data)
		}
	}
}

func TestListTasksLivePage(t *testing.T) {
	ctx, st, a, ac := newRecordedTurn(t)
	b, bc := runningTurn(t, ctx, st)
	backend, err := resp.Open(eventstest.URL(t, "valkey"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(backend.Close)
	log := &observedLog{Log: backend}
	h := answerHandler(st, log)
	turns := map[uuid.UUID]*store.TurnCheckpoint{a.ID: &ac, b.ID: &bc}
	for id, cp := range turns {
		if ok, err := h.events.Follow(ctx, id, cp.WriterID, time.Minute); err != nil || !ok {
			t.Fatal(ok, err)
		}
		*cp, err = st.SaveTurnCheckpoint(ctx, cp.WriterID, *cp, messageProgress(2, "", "start"))
		if err != nil {
			t.Fatal(err)
		}
	}
	publish := func(id uuid.UUID, prev, seq uint64, text string) {
		t.Helper()
		out := events.Output{Seq: seq, Prev: prev, PrevSaved: true, Type: "message.delta", Data: `{"text":"` + text + `"}`}
		if err := h.events.Publish(ctx, id, turns[id].WriterID, out); err != nil {
			t.Fatal(err)
		}
	}
	req := &a2a.ListTasksRequest{Status: a2a.TaskStateWorking, HistoryLength: new(int)}
	if page, err := h.ListTasks(ctx, req); err != nil || len(page.Tasks) != 2 || log.batches != 0 {
		t.Fatal(page, err, log.batches)
	}
	req.IncludeArtifacts = true
	check := func(first, second string, reads int) {
		t.Helper()
		log.batches, log.reads = 0, 0
		page, err := h.ListTasks(ctx, req)
		if err != nil || len(page.Tasks) != 2 || log.batches != 1 || log.reads != reads {
			t.Fatal(page, err, log.batches, log.reads)
		}
		want := map[string]string{a.ID.String(): first, b.ID.String(): second}
		for _, task := range page.Tasks {
			if len(task.Artifacts) != 1 || task.Artifacts[0].Parts[0].Text() != want[string(task.ID)] {
				t.Fatalf("task %s: got %v, want %q", task.ID, task.Artifacts, want[string(task.ID)])
			}
			delete(want, string(task.ID))
		}
	}

	publish(a.ID, 2, 5, "A")
	publish(a.ID, 5, 7, "B")
	log.tail = func() { publish(a.ID, 7, 9, "C") }
	check("startAB", "start", 0)

	// The missing link becomes durable after the pipeline. Read from the
	// new checkpoint, stopping at the original bound on both streams.
	publish(b.ID, 5, 7, "Y")
	log.tail = func() {
		bc, err = st.SaveTurnCheckpoint(ctx, bc.WriterID, bc, messageProgress(5, "start", "X"))
		if err != nil {
			t.Fatal(err)
		}
		publish(a.ID, 9, 11, "D")
		publish(b.ID, 7, 9, "Z")
	}
	check("startABC", "startXY", 1)
	log.tail = nil
	check("startABCD", "startXYZ", 0)

	cancelled, cancel := context.WithCancel(ctx)
	defer cancel()
	log.beforeTail = cancel
	if _, err := h.ListTasks(cancelled, req); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled page: %v", err)
	}
}

func TestListTasksAnswerDuringRead(t *testing.T) {
	testAnswerDuringRead(t, false)
}

func TestTurnPageAnswerDuringRead(t *testing.T) {
	testAnswerDuringRead(t, true)
}

func testAnswerDuringRead(t *testing.T, session bool) {
	ctx, st, turn, cp := newRecordedTurn(t)
	r := turnrecord.New()
	delta, err := r.Add(1, "approval.requested", `{"id":"1","options":[{"id":"once"}]}`)
	if err != nil {
		t.Fatal(err)
	}
	items, err := r.ChangedItems()
	if err != nil {
		t.Fatal(err)
	}
	progress := store.TurnProgress{Through: 1, LastOutput: 1, GeneratedBytes: 1, Items: items}
	if _, _, err := st.SaveTurnRequest(ctx, cp.WriterID, cp, progress, *delta.Request); err != nil {
		t.Fatal(err)
	}

	log := &observedLog{Log: memory.New()}
	h := answerHandler(st, log)
	log.tail = func() { t.Fatal("status-only read touched the output stream") }
	req := &a2a.ListTasksRequest{ContextID: turn.SessionID.String(), Status: a2a.TaskStateInputRequired, HistoryLength: new(int)}
	page, err := h.ListTasks(ctx, req)
	if err != nil || page.TotalSize != 1 || len(page.Tasks) != 1 || page.Tasks[0].Status.Message == nil ||
		page.Tasks[0].Status.State != req.Status || len(page.Tasks[0].History) != 0 {
		t.Fatal(page, err)
	}
	log.tail = func() {
		log.tail = nil
		msg := a2a.NewMessageForTask(a2a.MessageRoleUser, page.Tasks[0], a2a.NewTextPart("once"))
		if _, again, err := h.answer(ctx, msg); err != nil || again != nil {
			t.Fatal(again, err)
		}
	}
	if session {
		result := httptest.NewRecorder()
		if err := h.turnPage(result, httptest.NewRequestWithContext(ctx, "GET", "/", nil), turn.SessionID, 10, 1); err != nil {
			t.Fatal(err)
		}
		var shown v1.Turns
		if err := json.Unmarshal(result.Body.Bytes(), &shown); err != nil || len(shown.Turns) != 1 || shown.Turns[0].Waiting || shown.Turns[0].WaitingItem != 0 || !strings.Contains(result.Body.String(), `"answer"`) {
			t.Fatal(err, result.Body.String())
		}
		return
	}
	other, next := runningTurn(t, ctx, st)
	if _, _, err := st.SaveTurnRequest(ctx, next.WriterID, next, progress, *delta.Request); err != nil {
		t.Fatal(err)
	}
	req.ContextID = ""
	req.HistoryLength = nil
	if got, err := h.ListTasks(ctx, req); err != nil || log.batches != 1 || got.TotalSize != 1 || len(got.Tasks) != 1 ||
		string(got.Tasks[0].ID) != other.ID.String() || got.NextPageToken != "" {
		t.Fatalf("page after answer = %+v, %v", got, err)
	}
	req.Status = a2a.TaskStateWorking
	if got, err := h.ListTasks(ctx, req); err != nil || got.TotalSize != 1 || len(got.Tasks) != 1 || got.Tasks[0].Status.State != req.Status {
		t.Fatalf("working page = %+v, %v", got, err)
	}
}

func TestListTasksFinishDuringRead(t *testing.T) {
	ctx, st, turn, cp := newRecordedTurn(t)
	other, _ := runningTurn(t, ctx, st)
	log := &observedLog{Log: memory.New()}
	h := answerHandler(st, log)
	if held, err := h.events.Follow(ctx, turn.ID, cp.WriterID, time.Minute); err != nil || !held {
		t.Fatal(held, err)
	}
	log.beforeTail = func() {
		log.beforeTail = nil
		progress := messageProgress(1, "", "done")
		ended, err := st.FinishTurnRecord(ctx, cp.WriterID, cp, &progress, store.Outcome{StopReason: "end_turn"})
		if err != nil {
			t.Fatal(err)
		}
		if err := h.events.PublishLast(ctx, ended, cp.WriterID, ended.LastOutputSeq, ""); err != nil {
			t.Fatal(err)
		}
	}
	req := &a2a.ListTasksRequest{Status: a2a.TaskStateWorking}
	if got, err := h.ListTasks(ctx, req); err != nil || log.batches != 1 || got.TotalSize != 1 || len(got.Tasks) != 1 ||
		string(got.Tasks[0].ID) != other.ID.String() || got.NextPageToken != "" {
		t.Fatalf("working page after finish = %+v, %v", got, err)
	}
	req.Status = a2a.TaskStateCompleted
	got, err := h.ListTasks(ctx, req)
	if err != nil || got.TotalSize != 1 || len(got.Tasks) != 1 || got.Tasks[0].Status.State != req.Status ||
		len(got.Tasks[0].History) != 1 || got.Tasks[0].History[0].Parts[0].Text() != "done" {
		t.Fatalf("completed page = %+v, %v", got, err)
	}
}

func TestTurnReadAnswerWhileStreaming(t *testing.T) {
	ctx, st, turn, cp := newRecordedTurn(t)
	h := answerHandler(st, memory.New())
	task, view, err := h.snapshot(ctx, turn, nil)
	if err != nil {
		t.Fatal(err)
	}
	if held, err := h.events.Follow(ctx, turn.ID, cp.WriterID, time.Minute); err != nil || !held {
		t.Fatal(held, err)
	}
	r := turnrecord.New()
	push := func(seq uint64, kind, body string) {
		t.Helper()
		delta, err := r.Add(seq, kind, body)
		if err != nil {
			t.Fatal(err)
		}
		items, err := r.ChangedItems()
		if err != nil {
			t.Fatal(err)
		}
		progress := store.TurnProgress{Through: seq, LastOutput: seq, GeneratedBytes: int64(seq), Items: items}
		if delta.Request != nil {
			cp, _, err = st.SaveTurnRequest(ctx, cp.WriterID, cp, progress, *delta.Request)
		} else {
			cp, err = st.SaveTurnCheckpoint(ctx, cp.WriterID, cp, progress)
		}
		if err != nil {
			t.Fatal(err)
		}
		r.MarkSaved()
		if err := h.events.Publish(ctx, turn.ID, cp.WriterID, events.Output{Seq: seq, Prev: seq - 1, Type: kind, Data: body}); err != nil {
			t.Fatal(err)
		}
	}
	push(1, "message.delta", `{"text":"still working"}`)
	push(2, "approval.requested", `{"id":"1","options":[{"id":"once"}]}`)
	push(3, "approval.requested", `{"id":"2","options":[{"id":"once"}]}`)
	var prompts []string
	stream := taskStream{a2aHandler: h, turnView: view, task: task, activity: true, yield: func(event a2a.Event, err error) bool {
		switch update := event.(type) {
		case *a2a.TaskArtifactUpdateEvent:
			msg := a2a.NewMessageForTask(a2a.MessageRoleUser, task, a2a.NewTextPart("once"))
			if _, again, err := h.answer(ctx, msg); again != nil || err != nil {
				t.Fatal(again, err)
			}
		case *a2a.TaskStatusUpdateEvent:
			activity := update.Metadata[activityExtension].(map[string]any)
			if update.Status.State == a2a.TaskStateInputRequired {
				prompts = append(prompts, activity["data"].(map[string]any)["id"].(string))
				current, err := st.Turn(ctx, turn.ID)
				if err != nil || !update.Status.Timestamp.Equal(current.StatusChangedAt) {
					t.Fatalf("stream question at %v, current status at %v: %v", update.Status.Timestamp, current.StatusChangedAt, err)
				}
			} else if activity["waiting"] != false {
				t.Fatal(activity)
			}
		}
		return true
	}}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// Answer while sending the prefix, after reading its original waiting state.
	if done, err := stream.reconcile(ctx); err != nil || !done {
		t.Fatal(done, err)
	}
	if len(prompts) != 1 || prompts[0] != "2" {
		t.Fatal(prompts)
	}
}

func TestTurnReadSilentEnd(t *testing.T) {
	ctx, st, turn, cp := newRecordedTurn(t)
	h := a2aHandler{&api{store: st, events: events.New(memory.New(), time.Hour)}}
	task, view, err := h.snapshot(ctx, turn, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.FinishTurnRecord(ctx, cp.WriterID, cp, nil, store.Outcome{Unknown: true, Failure: store.Failure{Reason: store.FailureRunner}}); err != nil {
		t.Fatal(err)
	}
	var last *a2a.TaskStatusUpdateEvent
	stream := taskStream{a2aHandler: h, turnView: view, task: task, activity: true, yield: func(event a2a.Event, err error) bool {
		last = event.(*a2a.TaskStatusUpdateEvent)
		return true
	}}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := stream.follow(ctx, nil, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if last == nil || last.Status.State != a2a.TaskStateFailed || !strings.Contains(last.Status.Message.Parts[0].Text(), "Outcome unknown") {
		t.Fatal(last)
	}
}

func TestSessionSnapshotBound(t *testing.T) {
	log := &observedLog{Log: memory.New()}
	streams := events.New(log, time.Minute)
	ctx, id := t.Context(), uuid.New()
	publish := func(used uint64) {
		if err := streams.TellContext(ctx, id, events.ContextTold{Used: used}); err != nil {
			t.Fatal(err)
		}
	}
	for i := uint64(1); i <= 9; i++ {
		publish(i)
	}
	log.tail = func() { publish(10) }
	// The tenth takes the place of the ninth, whose position a reader of the
	// snapshot already has. It comes next.
	after, held, err := streams.SessionSnapshot(ctx, id)
	if err != nil || len(held) != 0 {
		t.Fatal(held, err)
	}
	next, err := streams.ReadSession(ctx, id, after, 0)
	if err != nil || len(next) != 1 || next[0].Data != `{"used":10}` {
		t.Fatal(next, err)
	}
}
