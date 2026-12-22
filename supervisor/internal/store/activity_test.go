package store_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
)

func (s supervisor) prepareActivity(session uuid.UUID) (uuid.UUID, store.TurnCheckpoint, store.Grant) {
	s.t.Helper()
	s.queue(session)
	id := s.dispatch().TurnID
	from, grant := s.claim(id, s.writer), s.grant(id)
	if ok, err := s.PrepareSession(ctx, id, s.writer, grant.SandboxUID, []byte("same")); err != nil || !ok {
		s.t.Fatal(ok, err)
	}
	return id, from, grant
}

func (s supervisor) startActivity(session uuid.UUID, pos store.SessionPosition) store.FollowedTurn {
	s.t.Helper()
	id, from, grant := s.prepareActivity(session)
	if _, err := s.GrantTurn(ctx, s.writer, from, grant, time.Minute); err != nil {
		s.t.Fatal(err)
	}
	turn, err := s.FollowTurn(ctx, id)
	if err != nil {
		s.t.Fatal(err)
	}
	until := time.Now().Add(time.Minute)
	turn.Checkpoint, _, err = s.StartTurnRecord(ctx, s.writer, turn.Checkpoint, store.TurnProgress{
		Through: 1, LastOutput: 1, GeneratedBytes: 100, SessionStream: &pos, RecoveryDeadline: &until,
	}, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	return turn
}

func (s supervisor) finishActivity(turn store.FollowedTurn, pos store.SessionPosition) error {
	_, err := s.FinishTurnRecord(ctx, s.writer, turn.Checkpoint, &store.TurnProgress{Through: 2, LastOutput: 1, GeneratedBytes: 200, SessionStream: &pos}, store.Outcome{StopReason: "end_turn"})
	return err
}

func (s supervisor) claimActivity(session uuid.UUID) store.Receiver {
	s.t.Helper()
	r, err := s.Receiver(ctx, session)
	if err != nil {
		s.t.Fatal(err)
	}
	r, err = s.ClaimReceiver(ctx, r)
	if err != nil {
		s.t.Fatal(err)
	}
	return r
}

func activity(pos store.SessionPosition, seq int64, work int, turn uuid.UUID, name, data string) store.ActivityEvent {
	key := ""
	if work > 0 {
		key = fmt.Sprintf(`,"work":{"start":%d,"turn_id":%q}`, work, turn)
	}
	return store.ActivityEvent{Seq: seq, Name: name, Body: json.RawMessage(fmt.Sprintf(`{"harness_id":%q,"session_id":"parent"%s,"data":%s}`, pos.Harness, key, data))}
}

func (s supervisor) saveActivity(r store.Receiver, events ...store.ActivityEvent) store.Receiver {
	s.t.Helper()
	saved, err := s.SaveActivity(ctx, r, events)
	if err != nil {
		s.t.Fatal(err)
	}
	return saved
}

func TestSessionActivity(t *testing.T) {
	t.Parallel()
	s := open(t)
	alice := store.Person{Issuer: "local", Subject: "alice"}
	bob := store.Person{Issuer: "local", Subject: "bob"}
	session := s.sessionAs(alice)
	server, err := s.CreateMcpServer(ctx, store.McpServer{Name: "docs", Transport: store.TransportHTTP, URL: "https://docs.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.SetSessionMcpServer(ctx, session, server.ID, true); err != nil {
		t.Fatal(err)
	}
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	first := s.startActivity(session, pos)
	pos.Through = 3
	if err := s.finishActivity(first, pos); !errors.Is(err, store.ErrSessionBehind) {
		t.Fatalf("premature finish: %v", err)
	}
	r := s.claimActivity(session)
	registration := activity(pos, 1, 0, uuid.Nil, "subagent.update", `{"sessionId":"child","title":"check","capabilities":{"cancel":{}}}`)
	start := activity(pos, 2, 2, first.ID, "subagent.update", `{"sessionId":"child","state":{"state":"running"}}`)
	question := activity(pos, 3, 2, first.ID, "approval.requested", `{"id":"3","options":[{"id":"allow"}]}`)
	if _, err := s.SaveActivity(ctx, r, []store.ActivityEvent{registration, question}); !errors.Is(err, store.ErrChanged) {
		t.Fatal(err)
	}
	r = s.saveActivity(r, registration, start, question)
	if err := s.finishActivity(first, pos); err != nil {
		t.Fatal(err)
	}
	if origin, _, err := s.RunningProvider(ctx, session); err != nil || origin.Owner != alice || origin.TurnID != first.ID {
		t.Fatalf("caller %+v %v", origin, err)
	}
	if origin, _, err := s.RunningMcpServer(ctx, session, server.ID); err != nil || origin.Owner != alice || origin.TurnID != first.ID {
		t.Fatal(origin, err)
	}
	if err = s.SetSessionMcpServer(ctx, session, server.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.RunningMcpServer(ctx, session, server.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if turn, err := s.SandboxCaller(ctx, session); err != nil || turn.Parent != first.ID {
		t.Fatal(turn.Parent, err)
	}
	if room, err := s.HasWorkerRoom(ctx, alice, uuid.New(), 1); err != nil || room {
		t.Fatal(room, err)
	}
	if idle, err := s.IdleSandboxes(ctx, 10); err != nil || len(idle) != 0 {
		t.Fatal(idle, err)
	}
	if idle, err := s.BeginReclaim(ctx, session, first.SandboxUID, time.Minute); err != nil || !idle.IsZero() {
		t.Fatal(idle, err)
	}
	if _, err := s.ExpireSession(ctx, session, time.Now()); !errors.Is(err, store.ErrSessionBusy) {
		t.Fatal(err)
	}

	id := store.ActivityID{Session: session, Stream: pos.ID, Seq: 3}
	if err := s.AnswerActivity(ctx, id, bob, "allow", time.Minute); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if err := s.AnswerActivity(ctx, id, alice, "bad", time.Minute); !errors.Is(err, store.ErrChanged) {
		t.Fatal(err)
	}
	if err := s.AnswerActivity(ctx, id, alice, "allow", time.Minute); err != nil {
		t.Fatal(err)
	}
	before, err := s.ActivityCommands(ctx, r)
	if err != nil || len(before) != 1 || before[0].Option != "allow" {
		t.Fatal(before, err)
	}
	other := s.another()
	next := other.claimActivity(session)
	if next.Control <= r.Control || next.Through != 3 {
		t.Fatal(next)
	}
	if err := s.AnswerActivity(ctx, id, alice, "allow", time.Hour); err != nil {
		t.Fatal(err)
	}
	if after, err := other.ActivityCommands(ctx, next); err != nil || len(after) != 1 || !before[0].Until.Equal(after[0].Until) {
		t.Fatal(after, err)
	}
	answer := activity(pos, 4, 2, first.ID, "approval.resolved", `{"id":"3","outcome":"selected","option_id":"allow"}`)
	if _, err := s.SaveActivity(ctx, r, []store.ActivityEvent{answer}); !errors.Is(err, store.ErrChanged) {
		t.Fatal(err)
	}
	next = other.saveActivity(next, answer)
	second := s.startActivity(session, next.SessionPosition)
	if origin, _, err := s.SandboxOrigin(ctx, session); err != nil || origin.Owner != alice || origin.TurnID != uuid.Nil {
		t.Fatal(origin, err)
	}
	if _, _, _, err := s.Submit(ctx, uuid.New(), store.Submission{AgentID: first.AgentID, Sender: alice, Delegation: first.Delegate()}, 0); !errors.Is(err, store.ErrDelegation) {
		t.Fatalf("accepted ambiguous parent: %v", err)
	}

	if origin, _, err := s.RunningProvider(ctx, session); err != nil || origin.Owner != alice || origin.TurnID != uuid.Nil {
		t.Fatal(origin, err)
	}
	if origin, err := s.SandboxCaller(ctx, session); err != nil || origin != (store.Delegation{}) {
		t.Fatal("ambiguous delegation", origin, err)
	}
	if room, err := s.HasWorkerRoom(ctx, alice, uuid.New(), 2); err != nil || !room {
		t.Fatal("counted twice", room, err)
	}
	id.Seq = 2
	if err := s.CancelWork(ctx, id, bob, false, time.Minute); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if err := s.CancelWork(ctx, id, bob, true, time.Minute); err != nil {
		t.Fatal(err)
	}
	if pending, err := s.ActivityCommands(ctx, next); err != nil || len(pending) != 1 || pending[0].Seq != 2 || pending[0].Option != "" {
		t.Fatal(pending, err)
	}
	body := activity(pos, 5, 2, first.ID, "session.message_chunk", `{"messageId":"m","text":"`+strings.Repeat("X", 80000)+`"}`)
	stop := activity(pos, 6, 2, first.ID, "subagent.update", `{"sessionId":"child","state":{"state":"idle","stopReason":"cancelled"}}`)
	next = s.saveActivity(next, body, stop)
	if next.Busy {
		t.Fatal("work still active")
	}
	if pending, err := s.ActivityCommands(ctx, next); err != nil || len(pending) != 0 {
		t.Fatal(pending, err)
	}
	id.Seq = 5
	if got, size, err := s.ActivityRange(ctx, id, 500, 1000); err != nil || size != len(body.Body) || string(got) != string(body.Body[500:1500]) {
		t.Fatal(size, err)
	}
	if usage, err := s.RootGeneration(ctx, first.ID); err != nil || usage.Events != 8 || usage.Bytes < 80000 {
		t.Fatal(usage, err)
	}
	if err := s.finishActivity(second, next.SessionPosition); err != nil {
		t.Fatal(err)
	}
	storetest.Exec(t, s.database, "update session_receivers set tail_until=now()")
	if retired, err := s.RetireReceiver(ctx, next); err != nil || !retired {
		t.Fatal(retired, err)
	}
	if _, _, err := s.RunningProvider(ctx, session); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if got := rows(t, s.database, "select count(*) from delegation_budgets"); got[0] != "0" {
		t.Fatal(got)
	}
	if got := rows(t, s.database, "select stop_reason=\x27cancelled\x27 and cancel_subject=\x27bob\x27 from session_work"); got[0] != "true" {
		t.Fatal(got)
	}
}

func TestLostActivity(t *testing.T) {
	t.Parallel()
	s := open(t)
	session := s.session()
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	first := s.startActivity(session, pos)
	r := s.saveActivity(s.claimActivity(session), activity(pos, 1, 1, first.ID, "subagent.update", `{"sessionId":"child","state":{"state":"running"}}`))
	if err := s.finishActivity(first, r.SessionPosition); err != nil {
		t.Fatal(err)
	}
	id := store.ActivityID{Session: session, Stream: pos.ID, Seq: 1}
	if err := s.CancelWork(ctx, id, store.Person{}, false, time.Second); !errors.Is(err, store.ErrCancelUnsupported) {
		t.Fatal(err)
	}
	until := time.Now().Add(time.Second)
	if err := s.InterruptReceiver(ctx, r, until); err != nil {
		t.Fatal(err)
	}
	next := s.another().claimActivity(session)
	if next.RecoverBy == nil || next.RecoverBy.Sub(until).Abs() > time.Microsecond {
		t.Fatal(next)
	}
	if err := s.LoseReceiver(ctx, r); !errors.Is(err, store.ErrChanged) {
		t.Fatal(err)
	}
	if err := s.LoseReceiver(ctx, next); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SandboxCaller(ctx, session); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if _, _, err := s.RunningProvider(ctx, session); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}

	// Loss fences this sandbox, not a replacement with the same name.
	if ok, err := s.ClearSandbox(ctx, session, first.Sandbox, first.SandboxUID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	s.sandbox(session, first.Sandbox, store.SandboxAwake)
	fresh := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	replacement := s.startActivity(session, fresh)
	if got := s.claimActivity(session); got.SessionPosition != fresh || replacement.SandboxUID == first.SandboxUID {
		t.Fatal(got)
	}
}

func TestSessionActivityTermination(t *testing.T) {
	for _, how := range []string{"session", "harness", "budget"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			s := open(t)
			session := s.session()
			pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
			turn := s.startActivity(session, pos)
			r := s.saveActivity(s.claimActivity(session),
				activity(pos, 1, 1, turn.ID, "subagent.update", `{"sessionId":"worker","state":{"state":"running"}}`),
				activity(pos, 2, 1, turn.ID, "approval.requested", `{"id":"2","options":[{"id":"once"}]}`))
			if err := s.finishActivity(turn, r.SessionPosition); err != nil {
				t.Fatal(err)
			}
			if room, err := s.HasWorkerRoom(ctx, turn.Sender, session, 1); err != nil || !room {
				t.Fatal(room, err)
			}
			child := store.Submission{AgentID: turn.AgentID, Delegation: turn.Delegate()}
			if _, queued, _, err := s.Submit(ctx, uuid.New(), child, 0); err != nil {
				t.Fatal(err)
			} else if _, _, err = s.CancelTurn(ctx, queued.ID, store.Person{}, ""); err != nil {
				t.Fatal(err)
			}
			switch how {
			case "session":
				if _, err := s.EndSession(ctx, session, ""); err != nil {
					t.Fatal(err)
				}
			case "harness":
				lost := store.ActivityEvent{Seq: 3, Name: "harness.ended", Body: json.RawMessage(fmt.Sprintf(`{"harness_id":%q,"reason":"disconnected"}`, pos.Harness))}
				r = s.saveActivity(r, lost)
				if r.Busy {
					t.Fatal(r)
				}
			case "budget":
				storetest.Exec(t, s.database, "update session_generation set events=$1", store.MaxTurnEvents)
				if _, err := s.SaveActivity(ctx, r, []store.ActivityEvent{activity(pos, 3, 1, turn.ID, "message.delta", `{"text":"more"}`)}); !errors.Is(err, store.ErrActivityLimit) {
					t.Fatal(err)
				}
				if current, err := s.Receiver(ctx, session); err != nil || current.Through != 2 {
					t.Fatal(current, err)
				}
				if err := s.LoseReceiver(ctx, r); err != nil {
					t.Fatal(err)
				}
			}
			if _, _, err := s.RunningProvider(ctx, session); !errors.Is(err, store.ErrNotFound) {
				t.Fatal(err)
			}
			if _, _, _, err := s.Submit(ctx, uuid.New(), child, 0); !errors.Is(err, store.ErrDelegation) {
				t.Fatal(err)
			}
			if got := rows(t, s.database, `select (select state from session_work),(select outcome from session_questions),
   (select count(*) from delegation_budgets)`); got[0] != "unknownunknown0" {
				t.Fatal(got)
			}
		})
	}
}

func TestActivityWithUnknownParent(t *testing.T) {
	t.Parallel()
	s := open(t)
	session := s.session()
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	first := s.startActivity(session, pos)
	r := s.saveActivity(s.claimActivity(session),
		activity(pos, 1, 0, uuid.Nil, "approval.requested", `{"id":"1","options":[{"id":"once"}]}`),
		activity(pos, 2, 2, uuid.Nil, "subagent.update", `{"sessionId":"worker","state":{"state":"requires_action"}}`))
	if err := s.finishActivity(first, r.SessionPosition); err != nil {
		t.Fatal(err)
	}
	second := s.startActivity(session, r.SessionPosition)
	r = s.saveActivity(r, activity(pos, 3, 2, uuid.Nil, "message.delta", `{"text":"continued"}`))
	if usage, err := s.RootGeneration(ctx, first.ID); err != nil || usage.Events != 5 {
		t.Fatal(usage, err)
	}
	if origin, err := s.SandboxCaller(ctx, session); err != nil || origin != (store.Delegation{}) {
		t.Fatal(origin, err)
	}
	if err := s.finishActivity(second, r.SessionPosition); err != nil {
		t.Fatal(err)
	}
	if got := rows(t, s.database, "select turn_id is null from session_work"); got[0] != "true" {
		t.Fatal(got)
	}
}

func TestSessionPrefixAcrossHandoff(t *testing.T) {
	t.Parallel()
	s := open(t)
	session := s.session()
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	first := s.startActivity(session, pos)
	r := s.claimActivity(session)
	pos.Through = 2
	until := time.Now().Add(time.Minute)
	if err := s.AwaitSession(ctx, s.writer, first.Checkpoint, pos, until); err != nil {
		t.Fatal(err)
	}
	r = s.saveActivity(r, activity(pos, 1, 1, first.ID, "subagent.update", `{"sessionId":"A","state":{"state":"running"}}`))
	if !r.CatchingUp || r.RecoverBy == nil {
		t.Fatal(r)
	}
	other := s.another()
	if err := other.AwaitSession(ctx, s.writer, first.Checkpoint, pos, until.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	next := other.claimActivity(session)
	if err := other.Recovered(ctx, next); err != nil {
		t.Fatal(err)
	}
	next, err := other.Receiver(ctx, session)
	if err != nil || next.RecoverBy == nil || next.RecoverBy.Sub(until).Abs() > time.Microsecond {
		t.Fatal(next, err)
	}
	next = other.saveActivity(next, activity(pos, 2, 1, first.ID, "message.delta", `{"text":"final prefix"}`))
	if next.RecoverBy != nil || next.CatchingUp {
		t.Fatal(next)
	}
	if err := s.finishActivity(first, pos); err != nil {
		t.Fatal(err)
	}

	s.queue(session)
	id := s.dispatch().TurnID
	s.claim(id, s.writer)
	if accepted, err := s.PrepareSession(ctx, id, s.writer, first.SandboxUID, []byte("new setup")); err != nil || accepted {
		t.Fatal(accepted, err)
	}
	other.saveActivity(next, activity(pos, 3, 1, first.ID, "subagent.update", `{"sessionId":"A","state":{"state":"idle","stopReason":"end_turn"}}`))
	// The parent may still follow up after the last child reports idle.
	storetest.Exec(t, s.database, "update session_receivers set tail_until = now() + interval '1 minute'")
	if accepted, err := s.PrepareSession(ctx, id, s.writer, first.SandboxUID, []byte("new setup")); err != nil || accepted {
		t.Fatal("replaced a harness before its follow-up", accepted, err)
	}
	if accepted, err := s.PrepareSession(ctx, id, s.writer, first.SandboxUID, []byte("same")); err != nil || !accepted {
		t.Fatal("blocked a compatible prompt", accepted, err)
	}
	storetest.Exec(t, s.database, "update session_receivers set tail_until = now()")
	if accepted, err := s.PrepareSession(ctx, id, s.writer, first.SandboxUID, []byte("new setup")); err != nil || !accepted {
		t.Fatal(accepted, err)
	}
}

func TestSessionLossDuringStartup(t *testing.T) {
	for _, when := range []string{"prepared", "granted", "activated"} {
		t.Run(when, func(t *testing.T) {
			t.Parallel()
			s := open(t)
			session := s.session()
			pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
			first := s.startActivity(session, pos)
			r := s.saveActivity(s.claimActivity(session), activity(pos, 1, 1, first.ID, "subagent.update", `{"sessionId":"child","state":{"state":"running"}}`))
			if err := s.finishActivity(first, r.SessionPosition); err != nil {
				t.Fatal(err)
			}
			_, from, grant := s.prepareActivity(session)
			lose := func() {
				if err := s.another().LoseReceiver(ctx, r); err != nil {
					t.Fatal(err)
				}
			}
			if when == "prepared" {
				lose()
			}
			granted, err := s.GrantTurn(ctx, s.writer, from, grant, time.Minute)
			if when == "prepared" {
				if !errors.Is(err, store.ErrChanged) {
					t.Fatal("grant after loss", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if when == "granted" {
				lose()
			}
			ok, err := s.CanActivate(ctx, from, grant, time.Minute)
			if err != nil || ok != (when == "activated") {
				t.Fatal("activation", ok, err)
			}
			if when == "activated" {
				lose()
				_, _, err = s.StartTurnRecord(ctx, s.writer, granted, store.TurnProgress{Through: 1, LastOutput: 1, GeneratedBytes: 100, SessionStream: &r.SessionPosition}, nil)
				if !errors.Is(err, store.ErrSessionLost) {
					t.Fatal("late start after loss", err)
				}
			}
			if _, err := s.SandboxCaller(ctx, session); !errors.Is(err, store.ErrNotFound) {
				t.Fatal("lost sandbox retained authority", err)
			}
			if _, err := s.Receiver(ctx, session); !errors.Is(err, store.ErrNotFound) {
				t.Fatal("receiver replaced on the same sandbox", err)
			}
		})
	}
}

func TestChildPatches(t *testing.T) {
	t.Parallel()
	s := open(t)
	session := s.session()
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	turn := s.startActivity(session, pos)
	r := s.claimActivity(session)
	patch := func(data, want string) {
		t.Helper()
		r = s.saveActivity(r, activity(pos, r.Through+1, 1, turn.ID, "subagent.update", data))
		got := rows(t, s.database, `select concat_ws('/', coalesce(title,'-'),state,cancellable::text) from session_work`)
		if len(got) != 1 || got[0] != want {
			t.Errorf("%s: got %v, want %s", data, got, want)
		}
	}
	patch(`{"sessionId":"A","title":"Build","state":{"state":"running"},"capabilities":{"cancel":{}}}`, "Build/running/true")
	patch(`{"sessionId":"A","title":null}`, "-/running/true")
	patch(`{"sessionId":"A","state":null}`, "-/unknown/true")
	if !r.Busy {
		t.Fatal("cleared state ended the work")
	}
	patch(`{"sessionId":"A","title":"Test","capabilities":null}`, "Test/unknown/false")
	patch(`{"sessionId":"A","state":{"state":"idle"}}`, "Test/idle/false")
	if r.Busy {
		t.Fatal("idle child still active")
	}
}

func TestPromptPreservesFollowUpWindow(t *testing.T) {
	t.Parallel()
	s := open(t)
	alice := store.Person{Issuer: "local", Subject: "alice"}
	session := s.sessionAs(alice)
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	first := s.startActivity(session, pos)
	r := s.saveActivity(s.claimActivity(session), activity(pos, 1, 1, first.ID, "subagent.update", `{"sessionId":"child","state":{"state":"running"}}`))
	if err := s.finishActivity(first, r.SessionPosition); err != nil {
		t.Fatal(err)
	}
	r = s.saveActivity(r, activity(pos, 2, 1, first.ID, "subagent.update", `{"sessionId":"child","state":{"state":"idle"}}`))
	deadline := func() string { return rows(t, s.database, "select tail_until from session_receivers")[0] }
	before := deadline()
	second := s.startActivity(session, r.SessionPosition)
	if got := deadline(); got != before {
		t.Errorf("changed follow-up deadline from %s to %s", before, got)
	}
	if caller, err := s.SandboxCaller(ctx, session); err != nil || caller.Parent != uuid.Nil {
		t.Error("attributed a possible follow-up to the new prompt", caller, err)
	}
	if err := s.finishActivity(second, r.SessionPosition); err != nil {
		t.Fatal(err)
	}
	if room, err := s.HasWorkerRoom(ctx, alice, uuid.New(), 1); err != nil || room {
		t.Error("worker released during follow-up", room, err)
	}
	if until, err := s.BeginSandboxSleep(ctx, session, second.SandboxUID, time.Minute); err != nil || !until.IsZero() {
		t.Error("slept during follow-up", until, err)
	}
	storetest.Exec(t, s.database, "update session_receivers set tail_until=now()")
	if retired, err := s.RetireReceiver(ctx, r); err != nil || !retired {
		t.Fatal(retired, err)
	}
}

func TestRetireSleepingReceiver(t *testing.T) {
	t.Parallel()
	s := open(t)
	session := s.session()
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	turn := s.startActivity(session, pos)
	r := s.saveActivity(s.claimActivity(session), activity(pos, 1, 1, turn.ID, "subagent.update", `{"sessionId":"child","state":{"state":"running"}}`))
	if err := s.finishActivity(turn, r.SessionPosition); err != nil {
		t.Fatal(err)
	}
	s.saveActivity(r, activity(pos, 2, 1, turn.ID, "subagent.update", `{"sessionId":"child","state":{"state":"idle","stopReason":"end_turn"}}`))
	storetest.Exec(t, s.database, "update session_receivers set tail_until = now()")

	// Voluntary sleep wins the race with the receiver's next sweep.
	until, err := s.BeginSandboxSleep(ctx, session, turn.SandboxUID, time.Minute)
	if err != nil || until.IsZero() {
		t.Fatal(until, err)
	}
	if err := s.SetSandboxState(ctx, session, turn.SandboxUID, 2, store.SandboxAsleep); err != nil {
		t.Fatal(err)
	}
	if _, err := s.EndSandboxSleep(ctx, session, turn.SandboxUID, until); err != nil {
		t.Fatal(err)
	}
	other := s.another()
	ids, err := other.Receiving(ctx)
	if err != nil || len(ids) != 1 || ids[0] != session {
		t.Fatal("receiver skipped after sleep", ids, err)
	}
	current := other.claimActivity(session)
	if !current.Retirable {
		t.Fatal("expected retirement without waking the sandbox")
	}
	if retired, err := other.RetireReceiver(ctx, current); err != nil || !retired {
		t.Fatal(retired, err)
	}
	if got := rows(t, s.database, "select count(*) from delegation_budgets"); got[0] != "0" {
		t.Error("outstanding generation budget", got)
	}
	if ended, err := s.ExpireSession(ctx, session, time.Now()); err != nil || ended.EndedAt == nil {
		t.Error("expiry", err)
	}
}

func TestUnconfirmedSessionPrefix(t *testing.T) {
	t.Parallel()
	s := open(t)
	alice := store.Person{Issuer: "local", Subject: "alice"}
	session := s.sessionAs(alice)
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New(), Through: 1}
	turn := s.startActivity(session, pos)
	stale := s.claimActivity(session)
	if room, err := s.HasWorkerRoom(ctx, alice, uuid.New(), 2); err != nil || !room {
		t.Fatal("counted the prompt and receiver twice", room, err)
	}
	s.finishRecord(turn.ID, s.writer, store.Outcome{Failure: store.Failure{Reason: store.FailureTimedOut}, Incomplete: true})
	if stale.RecoverBy == nil || !stale.CatchingUp {
		t.Error("missing recovery window for the starting position", stale)
	}
	if room, err := s.HasWorkerRoom(ctx, alice, uuid.New(), 1); err != nil || room {
		t.Error("lost the worker place before the prefix arrived", room, err)
	}
	// The decision to retire must still be checked at commit time.
	if retired, err := s.RetireReceiver(ctx, stale); err != nil || retired {
		t.Error("retired with an outstanding prefix", retired, err)
	}
	s.queue(session)
	id := s.dispatch().TurnID
	s.claim(id, s.writer)
	if ready, err := s.PrepareSession(ctx, id, s.writer, turn.SandboxUID, []byte("same")); err != nil || ready {
		t.Fatal("next prompt could replace the missing prefix", ready, err)
	}
	s.saveActivity(stale, activity(pos, 1, 1, turn.ID, "subagent.update", `{"sessionId":"child","state":{"state":"running"}}`))
	if ready, err := s.PrepareSession(ctx, id, s.writer, turn.SandboxUID, []byte("same")); err != nil || !ready {
		t.Fatal("confirmed child should allow a concurrent prompt", ready, err)
	}
}
