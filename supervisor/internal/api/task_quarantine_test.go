package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/events/memory"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

func TestTaskQuarantineCommit(t *testing.T) {
	for _, mode := range []string{"early", "commit", "rollback"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			database := storetest.New(t)
			ctx, st, turn, cp := recordedTurnIn(t, database)
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			h := answerHandler(st, memory.New())
			conn, err := pgx.Connect(ctx, database)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close(ctx)
			deadline := time.Now().Add(time.Second).Truncate(time.Millisecond)
			if mode == "early" {
				deadline = deadline.Add(time.Minute)
			}
			failure := store.Failure{Reason: store.FailureRunner, Message: "lost contact"}
			cp, err = st.RequestStop(ctx, cp, store.StopDecision{Failure: failure, ControlSeq: 1, Deadline: deadline})
			if err != nil {
				t.Fatal(err)
			}
			finish := func(ctx context.Context) error {
				_, err := st.FinishTurnRecord(ctx, cp.WriterID, cp, nil, store.Outcome{Unknown: true, Incomplete: true, Failure: failure})
				return err
			}
			before, view, err := h.snapshot(ctx, turn, nil)
			if err != nil || executionOf(view.turn) != v1.ExecutionStopping || before.Status.Message == nil {
				t.Fatal(before, err)
			}
			read := func() *a2a.Task {
				t.Helper()
				got, err := h.GetTask(ctx, &a2a.GetTaskRequest{ID: before.ID})
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			since := func(n int) *a2a.ListTasksResponse {
				t.Helper()
				got, err := h.ListTasks(ctx, &a2a.ListTasksRequest{StatusTimestampAfter: &deadline})
				if err != nil || got.TotalSize != n || len(got.Tasks) != n {
					t.Fatalf("since %v: %+v, %v, want %d", deadline, got, err, n)
				}
				return got
			}
			if mode == "early" {
				if err := finish(ctx); err != nil {
					t.Fatal(err)
				}
				if end := read(); end.Status.State != a2a.TaskStateFailed || end.Status.Timestamp.Before(*before.Status.Timestamp) || !end.Status.Timestamp.Before(deadline) {
					t.Fatal(end.Status)
				}
				since(0)
				return
			}

			// The latest turn updates session_status in an AFTER trigger.
			// Block there, after EndTurn has chosen the terminal timestamp.
			tx, err := conn.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			if _, err := tx.Exec(ctx, "select session_id from session_status where session_id=$1 for update", turn.SessionID); err != nil {
				t.Fatal(err)
			}
			write, abort := context.WithCancel(ctx)
			defer abort()
			done := make(chan error, 1)
			go func() { done <- finish(write) }()
			for {
				var blocked bool
				if err := tx.QueryRow(ctx, `select exists (select 1 from pg_locks
					where not granted and pg_backend_pid() = any(pg_blocking_pids(pid)))`).Scan(&blocked); err != nil {
					t.Fatal(err)
				}
				if blocked {
					break
				}
				select {
				case err := <-done:
					t.Fatalf("finish did not wait: %v", err)
				case <-time.After(time.Millisecond):
				}
			}
			_, other, _, err := st.CreateSession(ctx, agentOf(ctx).ID, uuid.New(), nil, 0, nil, store.Person{}, "")
			if err != nil || !other.StatusChangedAt.After(*before.Status.Timestamp) || !other.StatusChangedAt.Before(deadline) {
				t.Fatal(other, err)
			}
			<-time.After(time.Until(deadline))
			if control, err := st.FollowTurn(ctx, turn.ID); err != nil || !control.Quarantined {
				t.Fatalf("control did not honor the deadline: %+v, %v", control, err)
			}
			// Readers cannot depend on an uncommitted outcome or wait for it.
			checkSessionExecution(t, ctx, h, turn, v1.ExecutionStopping)
			got := read()
			if got.Status.Message == nil || got.Status.Message.ID != before.Status.Message.ID || !got.Status.Timestamp.Equal(*before.Status.Timestamp) {
				t.Errorf("exposed quarantine during finish: %v", got.Status)
			}
			current, err := st.Turn(ctx, turn.ID)
			if err != nil || executionOf(current) != v1.ExecutionStopping || !current.StatusChangedAt.Equal(*before.Status.Timestamp) {
				t.Errorf("stream read during finish: %+v, %v", current, err)
			}
			since(0)
			req := &a2a.ListTasksRequest{PageSize: 1, HistoryLength: new(int)}
			first, err := h.ListTasks(ctx, req)
			if err != nil || len(first.Tasks) != 1 || string(first.Tasks[0].ID) != other.ID.String() || first.NextPageToken == "" {
				t.Fatal(first, err)
			}

			if mode == "rollback" {
				abort()
				if err := <-done; err == nil {
					t.Fatal("finish committed while blocked")
				}
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			if mode == "commit" {
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			} else {
				// Wait for the cancelled writer's connection to release the row.
				if _, err := conn.Exec(ctx, "select id from turns where id=$1 for share", turn.ID); err != nil {
					t.Fatal(err)
				}
			}
			listed := since(1).Tasks[0]
			after := read()
			if after.Status.Timestamp.Before(deadline) || listed.ID != after.ID || !listed.Status.Timestamp.Equal(*after.Status.Timestamp) || listed.Status.State != after.Status.State {
				t.Fatal(listed.Status, after.Status)
			}
			if mode == "rollback" {
				if after.Status.State != a2a.TaskStateWorking || !after.Status.Timestamp.Equal(deadline) ||
					after.Status.Message == nil || after.Status.Message.ID == before.Status.Message.ID {
					t.Fatal(after.Status)
				}
			} else if after.Status.State != a2a.TaskStateFailed {
				t.Fatal(after.Status)
			}
			want := v1.ExecutionUnknown
			if mode == "rollback" {
				want = v1.ExecutionQuarantined
			}
			checkSessionExecution(t, ctx, h, turn, want)
			req.PageToken = first.NextPageToken
			if next, err := h.ListTasks(ctx, req); err != nil || next.TotalSize != 2 || len(next.Tasks) != 0 || next.NextPageToken != "" {
				t.Fatalf("task moved behind the cursor: %+v, %v", next, err)
			}
		})
	}
}

func checkSessionExecution(t *testing.T, ctx context.Context, h a2aHandler, turn store.Turn, want string) {
	t.Helper()
	get := func(handler func(http.ResponseWriter, *http.Request) error, out any) {
		t.Helper()
		req := httptest.NewRequestWithContext(ctx, "GET", "/", nil)
		req.SetPathValue("session", turn.SessionID.String())
		req.SetPathValue("agent", agentOf(ctx).ID.String())
		w := httptest.NewRecorder()
		if err := handler(w, req); err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			t.Fatal(err)
		}
	}
	var detail, change v1.Session
	var list v1.Sessions
	var history v1.Turns
	get(h.getSession, &detail)
	get(h.listSessions, &list)
	get(h.listTurns, &history)
	session, err := h.store.Session(ctx, turn.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	event, err := h.sessionTold(ctx, session)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(event.data, &change); err != nil {
		t.Fatal(err)
	}
	if len(history.Turns) != 1 || history.Turns[0].Execution != want {
		t.Errorf("turn history: %+v, want %s", history, want)
	}
	var listed v1.Session
	for _, s := range list.Sessions {
		if s.ID == turn.SessionID.String() {
			listed = s
		}
	}
	for name, s := range map[string]v1.Session{"detail": detail, "list": listed, "event": change} {
		if s.LastTurn == nil || s.LastTurn.ID != turn.ID.String() || s.LastTurn.Execution != want {
			t.Errorf("%s last turn: %+v, want %s", name, s.LastTurn, want)
		}
	}
}

func TestTaskQuarantineTime(t *testing.T) {
	for _, mode := range []string{"immediate", "deadline"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			ctx, st, turn, cp := newRecordedTurn(t)
			h := answerHandler(st, memory.New())
			until := time.Now().Add(time.Second)
			if mode == "immediate" {
				until = until.Add(time.Minute)
			}
			cp, err := st.RequestStop(ctx, cp, store.StopDecision{
				Failure:    store.Failure{Reason: store.FailureRunner, Message: "lost contact"},
				ControlSeq: 1, Deadline: until,
			})
			if err != nil {
				t.Fatal(err)
			}
			before, view, err := h.snapshot(ctx, turn, nil)
			if err != nil || executionOf(view.turn) != v1.ExecutionStopping || before.Status.Message == nil ||
				!before.Status.Timestamp.Before(until) {
				t.Fatal(before, err)
			}
			cutoff := before.Status.Timestamp.Add(time.Millisecond)
			request := &a2a.ListTasksRequest{Status: a2a.TaskStateWorking, StatusTimestampAfter: &cutoff}
			if got, err := h.ListTasks(ctx, request); err != nil || got.TotalSize != 0 || len(got.Tasks) != 0 {
				t.Fatalf("future quarantine leaked into list: %+v, %v", got, err)
			}
			// Place a second task strictly between stopping and quarantine.
			<-time.After(time.Until(cutoff))
			queued, _, err := st.CreateTurn(ctx, uuid.New(), turn.SessionID, nil, store.Person{}, "", 0)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "immediate" {
				<-time.After(time.Until(queued.StatusChangedAt.Add(time.Millisecond)))
				if err := st.QuarantineTurn(ctx, cp); err != nil {
					t.Fatal(err)
				}
			} else {
				// The deadline passes after selection, before the bodies are read.
				page, err := st.History(ctx, turn.SessionID, store.HistoryQuery{
					Tasks: &store.TaskList{AgentID: agentOf(ctx).ID, States: []string{store.TurnRunning}},
					Limit: 1, Budget: 1024, Admit: func(int64) error {
						if !time.Now().Before(until) {
							t.Fatal("deadline already passed before selection")
						}
						<-time.After(time.Until(until))
						return nil
					},
				})
				if err != nil || len(page.Turns) != 1 || page.Turns[0].Quarantined || !page.Turns[0].StatusChangedAt.Equal(*before.Status.Timestamp) {
					t.Errorf("mixed states in one snapshot: %+v, %v", page.Turns, err)
				}
			}
			held, err := st.FollowTurn(ctx, turn.ID)
			if err != nil || !held.Quarantined || held.Clock.Deadline == nil || held.Failure == nil {
				t.Fatal(held, err)
			}
			want := held.Clock.Deadline.Truncate(time.Millisecond)
			read := func() *a2a.Task {
				t.Helper()
				got, err := h.GetTask(ctx, &a2a.GetTaskRequest{ID: before.ID})
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			got := read()
			if got.Status.State != a2a.TaskStateWorking || got.Status.Message == nil || got.Status.Message.ID == before.Status.Message.ID ||
				!got.Status.Timestamp.Equal(want) || !want.After(queued.StatusChangedAt) {
				t.Errorf("stopping at %v, quarantine deadline %v, GetTask at %v", before.Status.Timestamp, want, got.Status.Timestamp)
			}
			for _, id := range []string{"", before.ContextID} {
				request.ContextID = id
				list, err := h.ListTasks(ctx, request)
				if err != nil || list.TotalSize != 1 || len(list.Tasks) != 1 || list.Tasks[0].ID != before.ID || !list.Tasks[0].Status.Timestamp.Equal(want) {
					t.Errorf("filtered quarantine: %+v, %v", list, err)
				}
				req := &a2a.ListTasksRequest{ContextID: id, PageSize: 1, HistoryLength: new(int)}
				first, err := h.ListTasks(ctx, req)
				if err != nil || len(first.Tasks) != 1 || first.Tasks[0].ID != before.ID || first.TotalSize != 2 || first.NextPageToken == "" {
					t.Errorf("quarantine did not move to the first page: %+v, %v", first, err)
					continue
				}
				req.PageToken = first.NextPageToken
				last, err := h.ListTasks(ctx, req)
				if err != nil || len(last.Tasks) != 1 || string(last.Tasks[0].ID) != queued.ID.String() || last.NextPageToken != "" {
					t.Errorf("page after quarantine: %+v, %v", last, err)
				}
			}
			var update *a2a.TaskStatusUpdateEvent
			stream := taskStream{a2aHandler: h, turnView: view, task: before, yield: func(event a2a.Event, err error) bool {
				update = event.(*a2a.TaskStatusUpdateEvent)
				return true
			}}
			if _, err := stream.reconcile(ctx); err != nil || update == nil || update.Status.Message == nil ||
				update.Status.Message.ID != got.Status.Message.ID || !update.Status.Timestamp.Equal(want) {
				t.Errorf("quarantine stream: %+v, %v", update, err)
			}
			if err := st.QuarantineTurn(ctx, held.Checkpoint); !errors.Is(err, store.ErrChanged) {
				t.Fatalf("repeated quarantine: %v", err)
			}
			writer := uuid.New()
			claimed, err := st.ClaimTurnWriter(ctx, held.Checkpoint, writer)
			if err != nil || !read().Status.Timestamp.Equal(want) {
				t.Errorf("writer change moved the deadline: %v", err)
			}
			if _, err := st.FinishTurnRecord(ctx, writer, claimed, nil, store.Outcome{Unknown: true, Incomplete: true, Failure: *held.Failure}); err != nil {
				t.Fatal(err)
			}
			if end := read(); end.Status.State != a2a.TaskStateFailed || end.Status.Timestamp.Before(want) {
				t.Fatal(end.Status)
			}
		})
	}
}
