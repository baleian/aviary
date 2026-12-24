package store_test

import (
	"bytes"
	"cmp"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

// asked returns a session whose first turn has ended, with a running command
// (event 1) and a subagent (event 2) that asks its owner twice (3 and 4).
func (s supervisor) asked(owner store.Person) (uuid.UUID, store.Receiver, store.FollowedTurn) {
	s.t.Helper()
	session := s.sessionAs(owner)
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	turn := s.startActivity(session, pos)
	question := `{"id":"%d","tool_call":{"id":"t","kind":"edit","title":%q,"input":{"description":"Say it"}},"options":[{"id":"once"},{"id":"no"}]}`
	r := s.saveActivity(s.claimActivity(session),
		activity(pos, 1, 1, turn.ID, "terminal.update", `{"terminalId":"job","command":"npm run dev","capabilities":{"cancel":{}}}`),
		activity(pos, 2, 2, turn.ID, "subagent.update", `{"sessionId":"child","description":"general-purpose","state":{"state":"running"}}`),
		activity(pos, 3, 2, turn.ID, "approval.requested", fmt.Sprintf(question, 3, "Write")),
		activity(pos, 4, 2, turn.ID, "approval.requested", fmt.Sprintf(question, 4, "Write again")))
	if err := s.finishActivity(turn, r.SessionPosition); err != nil {
		s.t.Fatal(err)
	}
	return session, r, turn
}

func TestWork(t *testing.T) {
	t.Parallel()
	s := open(t)
	alice := store.Person{Issuer: "local", Subject: "alice"}
	quiet := s.sessionAs(alice)
	if tracks, err := s.TracksWork(ctx, quiet); err != nil || tracks != nil {
		t.Fatal("told of a harness that has not started", tracks, err)
	}
	session, r, turn := s.asked(alice)
	if tracks, err := s.TracksWork(ctx, session); err != nil || tracks == nil || !*tracks {
		t.Fatal(tracks, err)
	}
	open, err := s.OpenWork(ctx, session)
	if err != nil || len(open) != 2 {
		t.Fatal(open, err)
	}
	command, child := open[0], open[1]
	if command.Kind != store.WorkTerminal || command.Title != "npm run dev" || !command.Cancellable ||
		command.Turn != turn.ID || command.TurnSeq != turn.Seq || command.State != "running" || command.Seq != 1 {
		t.Errorf("command = %+v", command)
	}
	if child.Kind != store.WorkSubagent || child.Title != "" || child.Description != "general-purpose" || child.Cancellable || child.Seq != 2 {
		t.Errorf("subagent = %+v", child)
	}
	if _, err := s.Work(ctx, quiet, command.ID); !errors.Is(err, store.ErrNotFound) {
		t.Error("found the work through another session", err)
	}
	counted := func(want store.Background) {
		t.Helper()
		got, err := s.Background(ctx, []uuid.UUID{quiet, session})
		if err != nil || got[session] != want || got[quiet] != (store.Background{}) {
			t.Errorf("background = %+v, want %+v: %v", got, want, err)
		}
	}
	counted(store.Background{Running: 2, Waiting: 2, Asked: store.Asked{ToolKind: "edit", Title: "Write", Description: "Say it"}})
	approvals, err := s.OpenApprovals(ctx, session)
	if err != nil || len(approvals) != 2 || approvals[0].Seq != 3 || approvals[0].Work != child.ID || !strings.Contains(string(approvals[0].Request), `"title":"Write"`) {
		t.Fatal(approvals, err)
	}
	if err := s.AnswerActivity(ctx, approvals[0].ActivityID, alice, "once", time.Minute); err != nil {
		t.Fatal(err)
	}
	next := store.Asked{ToolKind: "edit", Title: "Write again", Description: "Say it"}
	counted(store.Background{Running: 2, Waiting: 1, Asked: next})

	pos := r.SessionPosition
	r = s.saveActivity(r,
		activity(pos, 5, 1, turn.ID, "terminal.update", `{"terminalId":"job","exitStatus":{}}`),
		activity(pos, 6, 6, uuid.Nil, "parent.running", `{"capabilities":{"cancel":{}}}`),
		activity(pos, 7, 6, uuid.Nil, "message.delta", `{"text":"The server is up."}`))
	counted(store.Background{Running: 1, Waiting: 1, Asked: next, Responding: true})
	responses, err := s.Responses(ctx, session, []uuid.UUID{turn.ID}, uuid.Max, 10)
	if err != nil || len(responses) != 1 || responses[0].Kind != store.WorkResponse || responses[0].Turn != turn.ID || !responses[0].Cancellable {
		t.Fatal(responses, err)
	}
	r = s.saveActivity(r, activity(pos, 8, 6, uuid.Nil, "parent.idle", `{"stopReason":"cancelled"}`))
	if ended, err := s.Work(ctx, session, responses[0].ID); err != nil || ended.EndedAt == nil || ended.StopReason != "cancelled" {
		t.Error(ended, err)
	}
	// What started last ends first. The list has no responses.
	r = s.saveActivity(r,
		activity(pos, 9, 9, uuid.Nil, "terminal.update", `{"terminalId":"late","command":"make","exitStatus":null}`))
	open, err = s.OpenWork(ctx, session)
	if err != nil || len(open) != 2 || open[0].ID != child.ID || open[1].Title != "make" {
		t.Fatal(open, err)
	}
	r = s.saveActivity(r, activity(pos, 10, 9, uuid.Nil, "terminal.update", `{"terminalId":"late","exitStatus":{}}`))
	s.saveActivity(r, activity(pos, 11, 2, turn.ID, "subagent.update", `{"sessionId":"child","state":{"state":"idle","stopReason":"end_turn"}}`))
	var listed []uuid.UUID
	for before := uuid.Max; ; {
		page, err := s.EndedWork(ctx, session, before, 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		before = page[0].ID
		listed = append(listed, before)
	}
	if want := []uuid.UUID{child.ID, open[1].ID, command.ID}; !slices.Equal(listed, want) {
		t.Errorf("listed %v, want %v", listed, want)
	}
	if count, err := s.EndedWorkCount(ctx, session); err != nil || count != len(listed) {
		t.Errorf("%d have ended, %v, want %d", count, err, len(listed))
	}
}

// Work from before there were IDs gets one each. After that, an ID that the
// store forgets is an error, not one out of order.
func TestWorkIDs(t *testing.T) {
	t.Parallel()
	s := open(t)
	s.asked(store.Person{Issuer: "local", Subject: "alice"})
	for _, version := range []int64{60, 61} {
		if err := store.MigrateTo(ctx, s.database, version); err != nil {
			t.Fatal(err)
		}
	}
	for _, table := range []string{"session_work", "session_questions"} {
		if got := rows(t, s.database, "select count(distinct id) from "+table); !slices.Equal(got, []string{"2"}) {
			t.Errorf("%s has %v IDs, want 2", table, got)
		}
	}
	if got := rows(t, s.database, `select table_name from information_schema.columns
		where table_name in ('session_work', 'session_questions') and column_name = 'id' and column_default is not null`); len(got) != 0 {
		t.Errorf("%v have a default ID", got)
	}
}

func TestWorkEvents(t *testing.T) {
	t.Parallel()
	s := open(t)
	session := s.session()
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	turn := s.startActivity(session, pos)
	var events []store.ActivityEvent
	add := func(work int, name, data string) {
		events = append(events, activity(pos, int64(len(events)+1), work, turn.ID, name, data))
	}
	add(1, "terminal.update", `{"terminalId":"a"}`)
	add(2, "terminal.update", `{"terminalId":"b"}`)
	for range 3 {
		add(1, "terminal.output", `{"terminalId":"a","data":"YQ=="}`)
		add(2, "terminal.output", `{"terminalId":"b","data":"`+strings.Repeat("Yg==", 1<<17)+`"}`)
	}
	s.saveActivity(s.claimActivity(session), events...)
	command := func(start int64) store.ActivityID {
		return store.ActivityID{Session: session, Stream: pos.ID, Seq: start}
	}
	read := func(id store.ActivityID, position int64, last bool, limit int, wantMore bool, want ...int64) {
		t.Helper()
		var reserved int
		page, more, err := s.WorkEvents(ctx, id, position, last, limit, func(size int) error { reserved = size; return nil })
		if err != nil {
			t.Fatal(err)
		}
		var got []int64
		var size int
		for _, e := range page {
			got = append(got, e.Seq)
			size += len(e.Data)
		}
		if !slices.Equal(got, want) || more != wantMore || reserved < size {
			t.Errorf("events %v, more %v, reserved %d, want %v, %v", got, more, reserved, want, wantMore)
		}
	}
	read(command(1), 0, false, 10, false, 1, 3, 5, 7)
	read(command(1), 3, false, 1, true, 5)
	read(command(1), 7, false, 10, false)
	read(command(1), 100, true, 2, true, 5, 7)
	read(command(1), 5, true, 2, false, 1, 3)
	// Half a mebibyte each. A page never splits an event or comes up empty.
	read(command(2), 100, true, 10, true, 8)
	read(command(2), 2, false, 10, true, 4)
	refused := errors.New("busy")
	if page, _, err := s.WorkEvents(ctx, command(1), 0, false, 10, func(int) error { return refused }); !errors.Is(err, refused) || page != nil {
		t.Errorf("read %v without room: %v", page, err)
	}
}

// Each change names the one piece of work or the approval that changed.
// Output is not a change.
func TestWorkNotices(t *testing.T) {
	t.Parallel()
	s := open(t)
	alice := store.Person{Issuer: "local", Subject: "alice"}
	changes, _ := s.watchChanges()
	session, r, turn := s.asked(alice)
	all, err := s.OpenWork(ctx, session)
	if err != nil {
		t.Fatal(err)
	}
	command := store.Change{Kind: store.KindWork, ID: all[0].ID, Session: session}
	told := func(what string, want ...store.Change) {
		t.Helper()
		// A change of another kind closes the batch.
		fence := s.provider()
		var got []store.Change
		for {
			select {
			case c := <-changes:
				if c.Kind == store.KindProvider {
					if c.ID != fence.ID {
						continue
					}
					for _, c := range want {
						if !slices.Contains(got, c) {
							t.Errorf("%s: %+v is not among %+v", what, c, got)
						}
					}
					if len(want) == 0 && len(got) != 0 {
						t.Errorf("%s: told %+v", what, got)
					}
					return
				}
				got = append(got, c)
			case <-time.After(10 * time.Second):
				t.Fatal(what)
			}
		}
	}
	approvals, err := s.OpenApprovals(ctx, session)
	if err != nil {
		t.Fatal(err)
	}
	summary := store.Change{Kind: store.KindSession, ID: session}
	first := store.Change{Kind: store.KindApproval, ID: approvals[0].ID, Session: session}
	told("start", command, first, summary)
	pos := r.SessionPosition
	r = s.saveActivity(r, activity(pos, 5, 1, turn.ID, "terminal.output", `{"terminalId":"job","data":"b2s="}`))
	told("output")
	if err := s.AnswerActivity(ctx, approvals[0].ActivityID, alice, "once", time.Minute); err != nil {
		t.Fatal(err)
	}
	told("answer", first, summary)
	if err := s.CancelWork(ctx, all[0].ActivityID, alice, false, time.Minute); err != nil {
		t.Fatal(err)
	}
	told("stop", command)
	s.saveActivity(r, activity(pos, 6, 1, turn.ID, "terminal.update", `{"terminalId":"job","exitStatus":{}}`))
	told("exit", command, summary)
}

func TestWorkCancelAgain(t *testing.T) {
	t.Parallel()
	s := open(t)
	alice := store.Person{Issuer: "local", Subject: "alice"}
	operator := store.Person{Issuer: "local", Subject: "operator"}
	session, r, turn := s.asked(alice)
	all, err := s.OpenWork(ctx, session)
	if err != nil {
		t.Fatal(err)
	}
	command, child := all[0], all[1]
	if err := s.CancelWork(ctx, child.ActivityID, alice, false, time.Minute); !errors.Is(err, store.ErrCancelUnsupported) {
		t.Fatal(err)
	}
	cancel := func(by store.Person, want store.Person, commands int) {
		t.Helper()
		if err := s.CancelWork(ctx, command.ActivityID, by, by == operator, time.Minute); err != nil {
			t.Fatal(err)
		}
		got, err := s.Work(ctx, session, command.ID)
		if err != nil || got.CancelledBy != want || got.CancelAt == nil || !got.ConfirmBy.After(*got.CancelAt) {
			t.Fatalf("%+v: %v", got, err)
		}
		if pending, err := s.ActivityCommands(ctx, r); err != nil || len(pending) != commands {
			t.Fatal(pending, err)
		}
	}
	cancel(alice, alice, 1)
	cancel(operator, alice, 1)
	storetest.Exec(t, s.database, "update session_work set confirm_by = now() where confirm_by is not null")
	if pending, err := s.ActivityCommands(ctx, r); err != nil || len(pending) != 0 {
		t.Fatal(pending, err)
	}
	cancel(operator, operator, 1)
	// The harness can withdraw the capability while it stops the work.
	r = s.saveActivity(r, activity(r.SessionPosition, 5, 1, turn.ID, "terminal.update", `{"terminalId":"job","capabilities":null}`))
	cancel(alice, operator, 0)
	storetest.Exec(t, s.database, "update session_work set confirm_by = now() where confirm_by is not null")
	if err := s.CancelWork(ctx, command.ActivityID, alice, false, time.Minute); !errors.Is(err, store.ErrCancelUnsupported) {
		t.Fatal(err)
	}
	if got, err := s.Work(ctx, session, command.ID); err != nil || got.CancelledBy != operator {
		t.Error("forgot who asked", got.CancelledBy, err)
	}
}

func TestApprovalAnswerAgain(t *testing.T) {
	t.Parallel()
	s := open(t)
	alice := store.Person{Issuer: "local", Subject: "alice"}
	session, r, _ := s.asked(alice)
	approvals, err := s.OpenApprovals(ctx, session)
	if err != nil {
		t.Fatal(err)
	}
	id := approvals[0].ActivityID
	if err := s.AnswerActivity(ctx, id, alice, "once", time.Minute); err != nil {
		t.Fatal(err)
	}
	storetest.Exec(t, s.database, "update session_questions set answered_at = now() - interval '1 hour', confirm_by = now() where confirm_by is not null")
	if err := s.AnswerActivity(ctx, id, alice, "no", time.Minute); !errors.Is(err, store.ErrChanged) {
		t.Fatal("changed an answer that the harness may have", err)
	}
	if err := s.AnswerActivity(ctx, id, alice, "once", time.Minute); err != nil {
		t.Fatal(err)
	}
	if pending, err := s.ActivityCommands(ctx, r); err != nil || len(pending) != 1 || pending[0].Option != "once" {
		t.Fatal(pending, err)
	}
	// A client waits as long as the harness has from the last answer.
	if got, err := s.WorkApproval(ctx, session, approvals[0].ID); err != nil || got.ConfirmBy.Sub(*got.AnsweredAt) != time.Minute {
		t.Fatal(got.AnsweredAt, got.ConfirmBy, err)
	}
	// A stop takes the place of the answer. One that the harness did not act
	// on leaves the request to the owner again.
	storetest.Exec(t, s.database, "update session_work set cancellable = true")
	if err := s.CancelWork(ctx, store.ActivityID{Session: session, Stream: r.ID, Seq: 2}, alice, false, time.Minute); err != nil {
		t.Fatal(err)
	}
	if err := s.AnswerActivity(ctx, id, alice, "once", time.Minute); !errors.Is(err, store.ErrChanged) {
		t.Fatal("answered for work that is being stopped", err)
	}
	if pending, err := s.ActivityCommands(ctx, r); err != nil || len(pending) != 1 || pending[0].Option != "" {
		t.Fatal(pending, err)
	}
	storetest.Exec(t, s.database, "update session_work set confirm_by = now() where confirm_by is not null")
	storetest.Exec(t, s.database, "update session_questions set confirm_by = now()")
	if err := s.AnswerActivity(ctx, id, alice, "once", time.Minute); err != nil {
		t.Fatal(err)
	}
	if pending, err := s.ActivityCommands(ctx, r); err != nil || len(pending) != 1 || pending[0].Option != "once" {
		t.Fatal(pending, err)
	}
}

// A session waits for its owner while its background work asks, whatever its
// turns do.
func TestApprovalStatus(t *testing.T) {
	t.Parallel()
	s := open(t)
	alice := store.Person{Issuer: "local", Subject: "alice"}
	session, r, turn := s.asked(alice)
	status := func(want string) {
		t.Helper()
		if got := rows(t, s.database, "select status from session_status"); !slices.Equal(got, []string{want}) {
			t.Fatalf("status = %v, want %s", got, want)
		}
	}
	status("waiting")
	recent, err := s.RecentSessions(ctx, []uuid.UUID{turn.AgentID}, store.StatsScope{Caller: alice}, 1)
	if err != nil || len(recent) != 1 || !recent[0].NeedsResponse {
		t.Fatal(recent, err)
	}
	approvals, err := s.OpenApprovals(ctx, session)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AnswerActivity(ctx, approvals[0].ActivityID, alice, "once", time.Minute); err != nil {
		t.Fatal(err)
	}
	status("waiting")

	// The answer to the last open request and a new one settle the status in
	// either order. Hold both at the row that they update last.
	held := s.hold("select from session_status where session_id = $1 for update", session)
	done := make(chan error, 2)
	go func() { done <- s.AnswerActivity(ctx, approvals[1].ActivityID, alice, "once", time.Minute) }()
	go func() {
		_, err := s.SaveActivity(ctx, r, []store.ActivityEvent{activity(r.SessionPosition, 5, 2, turn.ID, "approval.requested", `{"id":"5","options":[{"id":"once"}]}`)})
		done <- err
	}()
	for deadline := time.Now().Add(10 * time.Second); rows(t, s.database, `select count(*) from pg_stat_activity
		where datname = current_database() and wait_event_type = 'Lock'`)[0] != "2"; {
		if time.Now().After(deadline) {
			t.Fatal("the two do not wait for the status")
		}
	}
	if err := held.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	status("waiting")
	approvals, err = s.OpenApprovals(ctx, session)
	if err != nil || len(approvals) != 3 {
		t.Fatal(approvals, err)
	}
	if err := s.AnswerActivity(ctx, approvals[2].ActivityID, alice, "once", time.Minute); err != nil {
		t.Fatal(err)
	}
	status("idle")
}

// Neither the work that has ended nor the output recorded beside a command
// is read to show what runs, a page of the list or the end of an output.
func TestWorkReads(t *testing.T) {
	t.Parallel()
	s := open(t)
	alice := store.Person{Issuer: "local", Subject: "alice"}
	session, r, turn := s.asked(alice)
	storetest.Exec(t, s.database, `insert into session_work (session_id, stream_id, start_seq, id, turn_id, charged_to, terminal_session, terminal_id, cancellable, state, ended_at)
		select $1, $2, n, ('00000000-0000-7000-8000-' || lpad(n::text, 12, '0'))::uuid, $3, $3, 'parent', n::text, false, 'idle', now() from generate_series(10, 3000) n`,
		session, r.ID, turn.ID)
	storetest.Exec(t, s.database, `insert into session_events (session_id, stream_id, seq, harness_id, work, name, body)
		select $1, $2, n, $3, case when n % 100 = 0 then 1 else 2 end, 'terminal.output', '{"data":{}}' from generate_series(10, 20000) n`,
		session, r.ID, r.Harness)
	storetest.Exec(t, s.database, `insert into session_questions (session_id, stream_id, request_seq, id, work, outcome)
		select $1, $2, n, ('00000000-0000-7000-8000-' || lpad(n::text, 12, '0'))::uuid, 2, 'selected' from generate_series(10, 3000) n`, session, r.ID)
	storetest.Exec(t, s.database, "vacuum analyze session_work, session_events, session_questions")
	command := store.ActivityID{Session: session, Stream: r.ID, Seq: 1}
	reads := indexReads(t, s.database, []string{"session_work", "session_events", "session_questions"}, func(reader supervisor) {
		if open, err := reader.OpenWork(ctx, session); err != nil || len(open) != 2 {
			t.Fatal(len(open), err)
		}
		page, err := reader.EndedWork(ctx, session, uuid.Max, 20)
		if err != nil || len(page) != 20 {
			t.Fatal(len(page), err)
		}
		if next, err := reader.EndedWork(ctx, session, page[19].ID, 20); err != nil || len(next) != 20 {
			t.Fatal(len(next), err)
		}
		if _, err := reader.Responses(ctx, session, []uuid.UUID{turn.ID}, uuid.Max, 10); err != nil {
			t.Fatal(err)
		}
		if _, err := reader.Background(ctx, []uuid.UUID{session}); err != nil {
			t.Fatal(err)
		}
		if asks, err := reader.OpenApprovals(ctx, session); err != nil || len(asks) != 2 {
			t.Fatal(asks, err)
		}
		if tail, more, err := reader.WorkEvents(ctx, command, 1<<40, true, 20, anySize); err != nil || len(tail) != 20 || !more {
			t.Fatal(len(tail), err)
		}
		if next, _, err := reader.WorkEvents(ctx, command, 19900, false, 20, anySize); err != nil || len(next) != 1 {
			t.Fatal(len(next), err)
		}
	})
	if reads > 200 {
		t.Errorf("read %d index entries, want at most 200", reads)
	}
}

// The status of a session is locked before its owner's storage, as when a turn
// opens a wait. The other order can deadlock with one.
func TestLostApprovalLocksStatusFirst(t *testing.T) {
	t.Parallel()
	s := open(t)
	alice := store.Person{Issuer: "local", Subject: "alice"}
	session, r, _ := s.asked(alice)
	held := s.hold("select from session_status where session_id = $1 for update", session)
	done := make(chan error, 1)
	go func() {
		_, err := s.SaveActivity(ctx, r, []store.ActivityEvent{activity(r.SessionPosition, 5, 0, uuid.Nil, "harness.ended", `{"reason":"disconnected"}`)})
		done <- err
	}()
	for deadline := time.Now().Add(10 * time.Second); rows(t, s.database, `select count(*) from pg_stat_activity
		where datname = current_database() and wait_event_type = 'Lock'`)[0] != "1"; {
		if time.Now().After(deadline) {
			t.Fatal("the loss does not wait for the status")
		}
	}
	if tag, err := held.Exec(ctx, "select from storage_accounts where subject = 'alice' for update nowait"); err != nil || tag.RowsAffected() != 1 {
		t.Error("the loss holds the storage account", tag, err)
	}
	if err := held.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if asks, err := s.OpenApprovals(ctx, session); err != nil || len(asks) != 0 {
		t.Error(asks, err)
	}
}

// A turn is listed with its last responses, and each of them with its last
// events, as far as a page has room.
func TestFollowUps(t *testing.T) {
	t.Parallel()
	s := open(t)
	session := s.session()
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	turn := s.startActivity(session, pos)
	var events []store.ActivityEvent
	add := func(work int, name, data string) int {
		events = append(events, activity(pos, int64(len(events)+1), cmp.Or(work, len(events)+1), uuid.Nil, name, data))
		return len(events)
	}
	var starts []int64
	for _, size := range []int{10, 300 << 10, 10, 200 << 10, 200 << 10, 200 << 10, 200 << 10, 200 << 10, 200 << 10} {
		work := add(0, "parent.running", "{}")
		starts = append(starts, int64(work))
		add(work, "message.delta", `{"text":"`+strings.Repeat("x", size)+`"}`)
		add(work, "parent.idle", "{}")
	}
	if err := s.finishActivity(turn, pos); err != nil {
		t.Fatal(err)
	}
	s.saveActivity(s.claimActivity(session), events...)
	list := func(before uuid.UUID, limit int, want ...int64) []store.Work {
		t.Helper()
		works, err := s.Responses(ctx, session, []uuid.UUID{turn.ID}, before, limit)
		if err != nil {
			t.Fatal(err)
		}
		var got []int64
		for _, w := range works {
			got = append(got, w.Seq)
		}
		if !slices.Equal(got, want) {
			t.Errorf("responses %v, want %v", got, want)
		}
		return works
	}
	last := list(uuid.Max, 2, starts[7:]...)
	if w, err := s.LastResponse(ctx, session); err != nil || w.ID != last[1].ID {
		t.Errorf("the last response is %v, want %v: %v", w.ID, last[1].ID, err)
	}
	list(last[0].ID, 100, starts[:7]...)
	all := list(uuid.Max, 100, starts...)
	var admitted []int
	admit := func(bytes int) error {
		admitted = append(admitted, bytes)
		return nil
	}
	found, err := s.LastEvents(ctx, session, all, admit)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for i, want := range []int{0, 0, 0, 1, 3, 3, 3, 3, 3} {
		got := found[all[i].ID]
		if len(got) != want {
			t.Errorf("response %d has %d events, want %d", i+1, len(got), want)
		}
		for _, e := range got {
			total += len(e.Data)
		}
	}
	// It asks once, for what it reads: the data with a little around each.
	if len(admitted) != 1 || admitted[0] < total || admitted[0] > min(total+8<<10, store.WorkPageBytes) {
		t.Errorf("read %d bytes with room for %v", total, admitted)
	}
	full := errors.New("no room")
	if found, err := s.LastEvents(ctx, session, all, func(int) error { return full }); err != full || len(found) != 0 {
		t.Errorf("without room, read %d responses: %v", len(found), err)
	}
	// Alone, one that is too large has its end, and a small one all of it.
	for i, want := range []int{3, 1} {
		found, err := s.LastEvents(ctx, session, all[i:i+1], admit)
		if err != nil || len(found[all[i].ID]) != want {
			t.Errorf("response %d alone has %d events, want %d: %v", i+1, len(found[all[i].ID]), want, err)
		}
	}
}

// A response goes on with its turn if the work that ended right before it is
// of that turn, or of a response to it.
func TestFollowUpContinues(t *testing.T) {
	t.Parallel()
	s := open(t)
	session := s.session()
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	first := s.startActivity(session, pos)
	r := s.claimActivity(session)
	var seq int64
	save := func(work int64, turn uuid.UUID, name, data string) int64 {
		t.Helper()
		seq++
		r = s.saveActivity(r, activity(pos, seq, int(cmp.Or(work, seq)), turn, name, data))
		return cmp.Or(work, seq)
	}
	command := func(turn uuid.UUID) int64 {
		return save(0, turn, "terminal.update", fmt.Sprintf(`{"terminalId":"t%d","command":"sleep 20"}`, seq+1))
	}
	ends := func(work int64, turn uuid.UUID) {
		save(work, turn, "terminal.update", fmt.Sprintf(`{"terminalId":"t%d","exitStatus":{}}`, work))
	}
	respond := func(within func()) {
		work := save(0, uuid.Nil, "parent.running", "{}")
		within()
		save(work, uuid.Nil, "parent.idle", `{"stopReason":"end_turn","usage":{"total_tokens":30,"input_tokens":4,"output_tokens":1,"cached_read_tokens":25}}`)
	}
	later := func() {
		storetest.Exec(t, s.database, "update session_work set started_at = started_at - interval '2 minutes', ended_at = ended_at - interval '2 minutes'")
	}
	nothing := func() {}

	server, logs, build := command(first.ID), command(first.ID), command(first.ID)
	if err := s.finishActivity(first, r.SessionPosition); err != nil {
		t.Fatal(err)
	}
	r = s.claimActivity(session)
	var again int64
	ends(build, first.ID)
	respond(func() { again = command(uuid.Nil) })
	ends(again, uuid.Nil)
	respond(nothing)
	later()
	// It is not known what this one is about.
	respond(nothing)
	later()

	second := s.startActivity(session, r.SessionPosition)
	r = s.claimActivity(session)
	test, lint, bench := command(second.ID), command(second.ID), command(second.ID)
	if err := s.finishActivity(second, r.SessionPosition); err != nil {
		t.Fatal(err)
	}
	r = s.claimActivity(session)
	ends(server, first.ID)
	respond(nothing)
	// The response before was about the other one.
	ends(test, second.ID)
	respond(nothing)
	// One of the two is of a turn before.
	ends(logs, first.ID)
	ends(lint, second.ID)
	respond(nothing)
	// What ended long before is not what the agent responds to.
	ends(bench, second.ID)
	later()
	respond(nothing)

	works, err := s.Responses(ctx, session, []uuid.UUID{first.ID, second.ID}, uuid.Max, 10)
	if err != nil {
		t.Fatal(err)
	}
	var got []bool
	for _, w := range works {
		got = append(got, w.Continues)
		if w.Usage == nil || w.Usage.TotalTokens != 30 || w.Usage.CachedReadTokens == nil || *w.Usage.CachedReadTokens != 25 {
			t.Errorf("a response took %+v", w.Usage)
		}
	}
	if want := []bool{true, true, false, false, true, false, false}; !slices.Equal(got, want) {
		t.Errorf("the responses continue their turns: %v, want %v", got, want)
	}
	if commands, err := s.EndedWork(ctx, session, uuid.Max, 10); err != nil || len(commands) != 7 || commands[0].Continues || commands[0].Usage != nil {
		t.Errorf("the commands are %+v: %v", commands, err)
	}
}

// The pictures that a response gets take no room in lists, which tell of each
// of them, and of every step before them. The event keeps all of it.
func TestFollowUpMedia(t *testing.T) {
	t.Parallel()
	s := open(t)
	session := s.session()
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	turn := s.startActivity(session, pos)
	if err := s.finishActivity(turn, pos); err != nil {
		t.Fatal(err)
	}
	var events []store.ActivityEvent
	add := func(name, data string) {
		events = append(events, activity(pos, int64(len(events)+1), 1, uuid.Nil, name, data))
	}
	picture := func(n int) string {
		return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{byte(n)}, 300<<10))
	}
	add("parent.running", "{}")
	for n := range 4 {
		content := fmt.Sprintf(`[{"type":"text","text":"Saved %d"},{"type":"image","mimeType":"image/png","data":%q}]`, n, picture(n))
		add("tool.update", fmt.Sprintf(`{"id":"%d","status":"completed","output":%s,"content":%s}`, n, content, content))
	}
	add("message.delta", `{"text":"Done."}`)
	add("parent.idle", "{}")
	s.saveActivity(s.claimActivity(session), events...)
	works, err := s.Responses(ctx, session, []uuid.UUID{turn.ID}, uuid.Max, 1)
	if err != nil || len(works) != 1 {
		t.Fatal(works, err)
	}
	response := works[0].ActivityID
	check := func(what string, got []store.WorkEvent, read int) {
		t.Helper()
		if len(got) != len(events) || read > 16<<10 {
			t.Fatalf("%s has %d of %d events in %d bytes", what, len(got), len(events), read)
		}
		for n, e := range got[1:5] {
			want := fmt.Sprintf(`{"content":[{"text":"Saved %d","type":"text"},{"mimeType":"image/png","size":%d,"type":"image"}],"id":"%d","status":"completed"}`, n, 300<<10, n)
			if !sameJSON(e.Data, []byte(want)) || len(e.Omitted) != 1 || e.Omitted["output"] < 400<<10 {
				t.Errorf("%s has %s without %v, want %s", what, e.Data, e.Omitted, want)
			}
		}
	}
	var read int
	admit := func(bytes int) error { read = bytes; return nil }
	last, err := s.LastEvents(ctx, session, works, admit)
	if err != nil {
		t.Fatal(err)
	}
	check("the list of turns", last[works[0].ID], read)
	page, more, err := s.WorkEvents(ctx, response, 1<<40, true, 100, admit)
	if err != nil || more {
		t.Fatal(more, err)
	}
	check("the list of events", page, read)

	whole, err := s.WorkEvent(ctx, response, 3, admit)
	if err != nil || !sameJSON(whole.Data, dataOf(t, events[2])) || read != len(events[2].Body) {
		t.Errorf("event 3 has %d bytes with room for %d: %v", len(whole.Data), read, err)
	}
	// It is in the event twice.
	if stored := rows(t, s.database, "select octet_length(body) < 420 * 1024 from session_events where seq = 3"); stored[0] != "true" {
		t.Error("the picture of event 3 is stored twice")
	}
	if media, ok := whole.Media(1); !ok || media.Type != "image/png" || !bytes.Equal(media.Data, bytes.Repeat([]byte{1}, 300<<10)) {
		t.Errorf("the picture of event 3 is %q of %d bytes", media.Type, len(media.Data))
	}
	if _, ok := whole.Media(2); ok {
		t.Error("event 3 has another picture")
	}
	if _, err := s.WorkEvent(ctx, response, 40, admit); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("an event that is not there: %v", err)
	}
}

func dataOf(t *testing.T, e store.ActivityEvent) json.RawMessage {
	t.Helper()
	var body struct{ Data json.RawMessage }
	if err := json.Unmarshal(e.Body, &body); err != nil {
		t.Fatal(err)
	}
	return body.Data
}

// Lists show an event without its long fields, and with the size of each file
// in a long content in place of its bytes.
func TestEventBriefs(t *testing.T) {
	t.Parallel()
	s := open(t)
	session := s.session()
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	if err := s.finishActivity(s.startActivity(session, pos), pos); err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("x", store.BriefBytes)
	png := `{"type":"image","mimeType":"image/png","data":"` + strings.Repeat("AAAA", 3000) + `"}`
	sized := `{"type":"image","mimeType":"image/png","size":9000}`
	tests := []struct {
		name, event, data string
		want              string
		omitted           []string
	}{
		{"a long input", "tool.call", `{"id":"1","input":"` + long + `","output":"ok","unknown":"` + long + `"}`,
			`{"id":"1","output":"ok","unknown":"` + long + `"}`, []string{"input"}},
		{"a picture and a short text", "tool.update", `{"id":"1","content":[{"type":"text","text":"Saved"},` + png + `]}`,
			`{"id":"1","content":[{"type":"text","text":"Saved"},` + sized + `]}`, nil},
		{"a picture and a long text", "tool.update", `{"id":"1","content":[{"type":"text","text":"` + long + `"},` + png + `]}`,
			`{"id":"1","content":[` + sized + `]}`, []string{"content"}},
		{"files", "tool.update", `{"content":[{"type":"resource","resource":{"uri":"file:///a/b.html","mimeType":"text/html","text":"` + long + `"}},
			{"type":"resource","resource":{"uri":"file:///c.pdf","blob":"AAAA"}},{"type":"resource_link","uri":"file:///d","name":"d","size":7}]}`,
			`{"content":[{"type":"resource","resource":{"uri":"file:///a/b.html","mimeType":"text/html"},"size":8192},
			{"type":"resource","resource":{"uri":"file:///c.pdf"},"size":3},{"type":"resource_link","uri":"file:///d","name":"d","size":7}]}`, nil},
		{"a long change", "tool.update", `{"id":"1","content":[{"type":"diff","path":"a","newText":"` + long + `"}]}`,
			`{"id":"1"}`, []string{"content"}},
		{"a picture that is none", "tool.update", `{"id":"1","content":[{"type":"image","data":"-` + long + `"}]}`,
			`{"id":"1"}`, []string{"content"}},
		{"a content that is no list", "tool.update", `{"id":"1","content":"` + long + `"}`, `{"id":"1"}`, []string{"content"}},
		{"a small picture", "tool.update", `{"content":[{"type":"image","mimeType":"image/png","data":"AAAA"}]}`,
			`{"content":[{"type":"image","mimeType":"image/png","data":"AAAA"}]}`, nil},
		{"a picture in a message", "message.delta", `{"content":` + png + `,"message_id":"m"}`, `{"content":` + sized + `,"message_id":"m"}`, nil},
		{"a long message", "message.delta", `{"text":"` + long + `"}`, `{"text":"` + long + `"}`, nil},
	}
	events := []store.ActivityEvent{activity(pos, 1, 1, uuid.Nil, "parent.running", "{}")}
	for n, test := range tests {
		events = append(events, activity(pos, int64(n+2), 1, uuid.Nil, test.event, test.data))
	}
	s.saveActivity(s.claimActivity(session), events...)
	work := store.ActivityID{Session: session, Stream: pos.ID, Seq: 1}
	kept, _, err := s.WorkEvents(ctx, work, 1, false, 100, anySize)
	if err != nil || len(kept) != len(tests) {
		t.Fatal(len(kept), err)
	}
	// Events from before briefs were kept are shortened as they are read.
	storetest.Exec(t, s.database, "update session_events set brief = null")
	old, _, err := s.WorkEvents(ctx, work, 1, false, 100, anySize)
	if err != nil || len(old) != len(tests) {
		t.Fatal(len(old), err)
	}
	for n, test := range tests {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(test.data), &fields); err != nil {
			t.Fatal(err)
		}
		omitted := map[string]int{}
		for _, field := range test.omitted {
			omitted[field] = len(fields[field])
		}
		for _, e := range []store.WorkEvent{kept[n], old[n]} {
			if !sameJSON(e.Data, []byte(test.want)) || !maps.Equal(e.Omitted, omitted) {
				t.Errorf("%s: lists show %.300s without %v, want %.300s without %v", test.name, e.Data, e.Omitted, test.want, omitted)
			}
		}
		if whole, err := s.WorkEvent(ctx, work, int64(n+2), anySize); err != nil || !sameJSON(whole.Data, []byte(test.data)) {
			t.Errorf("%s: the event is %.300s: %v", test.name, whole.Data, err)
		}
	}
}
