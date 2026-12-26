package store_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
	"aviary/supervisor/internal/turnrecord"
)

func (s supervisor) prepareActivity(session uuid.UUID) (uuid.UUID, store.TurnCheckpoint, store.Grant) {
	s.t.Helper()
	s.queue(session)
	id := s.dispatch().TurnID
	from, grant := s.claim(id, s.writer), s.grant(id)
	if ok, _, err := s.PrepareSession(ctx, id, s.writer, grant.SandboxUID, []byte("same")); err != nil || !ok {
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
		Through: 1, LastOutput: 1, GeneratedBytes: 100, SessionStream: &pos, SessionDeadline: &until,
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

// worksOn leaves background work in the session, whose turn has ended.
func (s supervisor) worksOn(session uuid.UUID) {
	s.t.Helper()
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	turn := s.startActivity(session, pos)
	r := s.saveActivity(s.claimActivity(session), activity(pos, 1, 1, turn.ID, "subagent.update", `{"sessionId":"child","state":{"state":"running"}}`))
	if err := s.finishActivity(turn, r.SessionPosition); err != nil {
		s.t.Fatal(err)
	}
}

func activity(pos store.SessionPosition, seq int64, work int, turn uuid.UUID, name, data string) store.ActivityEvent {
	key := ""
	if work > 0 {
		key = fmt.Sprintf(`,"work":{"start":%d,"turn_id":%q}`, work, turn)
	}
	return store.ActivityEvent{Seq: seq, Name: name, Body: json.RawMessage(fmt.Sprintf(`{"harness_id":%q,"session_id":"parent"%s,"data":%s}`, pos.Harness, key, data))}
}

func anySize(int) error { return nil }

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

	id := store.ActivityID{Session: session, Stream: pos.ID, Seq: 3}
	if err := s.AnswerActivity(ctx, id, bob, "allow", time.Minute); !errors.Is(err, store.ErrNotFound) {
		t.Fatal(err)
	}
	if err := s.AnswerActivity(ctx, id, alice, "bad", time.Minute); !errors.Is(err, store.ErrNoOption) {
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
	if _, _, _, err := s.Submit(ctx, uuid.New(), store.Submission{AgentID: first.AgentID, Sender: alice, Delegation: first.Delegate()}, store.Limits{}); !errors.Is(err, store.ErrDelegation) {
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
	events, _, err := s.WorkEvents(ctx, id, 4, false, 1, anySize)
	if err != nil || len(events) != 1 || events[0].Seq != 5 || !strings.Contains(string(events[0].Data), strings.Repeat("X", 80000)) {
		t.Fatal(len(events), err)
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
	if got := rows(t, s.database, "select count(*) from session_generation where not settled"); got[0] != "0" {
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
	for _, how := range []string{"session", "disconnected", "output_limit", "budget"} {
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
			if _, queued, _, err := s.Submit(ctx, uuid.New(), child, store.Limits{}); err != nil {
				t.Fatal(err)
			} else if _, _, err = s.CancelTurn(ctx, queued.ID, store.Person{}, ""); err != nil {
				t.Fatal(err)
			}
			switch how {
			case "session":
				if _, err := s.EndSession(ctx, session, ""); err != nil {
					t.Fatal(err)
				}
			case "disconnected", "output_limit":
				lost := store.ActivityEvent{Seq: 3, Name: "harness.ended", Body: json.RawMessage(fmt.Sprintf(`{"harness_id":%q,"reason":%q}`, pos.Harness, how))}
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
			if _, _, _, err := s.Submit(ctx, uuid.New(), child, store.Limits{}); !errors.Is(err, store.ErrDelegation) {
				t.Fatal(err)
			}
			if got := rows(t, s.database, `select (select state from session_work),(select outcome from session_questions),
   (select count(*) from session_generation where not settled)`); got[0] != "unknownunknown0" {
				t.Fatal(got)
			}
			// Only what the person can do something about is told.
			want := ""
			if how == "output_limit" {
				want = how
			}
			if got := rows(t, s.database, "select coalesce(stop_reason, '') from session_work"); got[0] != want {
				t.Fatalf("the work was lost for %q, want %q", got[0], want)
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
	if accepted, _, err := s.PrepareSession(ctx, id, s.writer, first.SandboxUID, []byte("new setup")); err != nil || accepted {
		t.Fatal(accepted, err)
	}
	other.saveActivity(next, activity(pos, 3, 1, first.ID, "subagent.update", `{"sessionId":"A","state":{"state":"idle","stopReason":"end_turn"}}`))
	// The parent may still follow up after the last child reports idle.
	storetest.Exec(t, s.database, "update session_receivers set tail_until = now() + interval '1 minute'")
	if accepted, _, err := s.PrepareSession(ctx, id, s.writer, first.SandboxUID, []byte("new setup")); err != nil || accepted {
		t.Fatal("replaced a harness before its follow-up", accepted, err)
	}
	if accepted, _, err := s.PrepareSession(ctx, id, s.writer, first.SandboxUID, []byte("same")); err != nil || !accepted {
		t.Fatal("blocked a compatible prompt", accepted, err)
	}
	storetest.Exec(t, s.database, "update session_receivers set tail_until = now()")
	if accepted, _, err := s.PrepareSession(ctx, id, s.writer, first.SandboxUID, []byte("new setup")); err != nil || !accepted {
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

// The runner replaces a harness only once nothing of it goes on, so what was
// lost of that one holds back no turn on the next.
func TestSessionLossBeforeAnotherHarness(t *testing.T) {
	for what, next := range map[string]func(*store.SessionPosition){
		"on the same stream": func(pos *store.SessionPosition) { pos.Harness = uuid.New() },
		"of another runner":  func(pos *store.SessionPosition) { *pos = store.SessionPosition{ID: uuid.New(), Harness: uuid.New()} },
	} {
		t.Run(what, func(t *testing.T) {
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
			granted, err := s.GrantTurn(ctx, s.writer, from, grant, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.another().LoseReceiver(ctx, r); err != nil {
				t.Fatal(err)
			}
			pos = r.SessionPosition
			next(&pos)
			if _, _, err = s.StartTurnRecord(ctx, s.writer, granted, store.TurnProgress{Through: 1, LastOutput: 1, GeneratedBytes: 100, SessionStream: &pos}, nil); err != nil {
				t.Fatal("start after the loss of another harness", err)
			}
			if got, err := s.Receiver(ctx, session); err != nil || got.SessionPosition != pos || got.Busy || got.RecoverBy != nil {
				t.Fatalf("receiver = %+v, %v, want %+v", got, err, pos)
			}
			if _, err := s.SandboxCaller(ctx, session); err != nil {
				t.Fatal("the turn has no authority", err)
			}
			// Whoever followed the last harness can be late to notice.
			if err := s.InterruptReceiver(ctx, r, time.Now()); !errors.Is(err, store.ErrChanged) {
				t.Fatal("interrupted the next harness", err)
			}
			if err := s.LoseReceiver(ctx, r); !errors.Is(err, store.ErrChanged) {
				t.Fatal("lost the next harness", err)
			}
			if got, err := s.Receiver(ctx, session); err != nil || got.RecoverBy != nil {
				t.Fatalf("receiver = %+v, %v", got, err)
			}
		})
	}
}

func TestSessionRecoversOnTheSameSandbox(t *testing.T) {
	t.Parallel()
	s := open(t)
	session := s.session()
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	first := s.startActivity(session, pos)
	r := s.saveActivity(s.claimActivity(session), activity(pos, 1, 1, first.ID, "subagent.update", `{"sessionId":"child","state":{"state":"running"}}`))
	if err := s.finishActivity(first, r.SessionPosition); err != nil {
		t.Fatal(err)
	}
	if err := s.LoseActivity(ctx, session, "another sandbox", store.FailureOutOfMemory); err != nil {
		t.Fatal(err)
	}
	if kept, err := s.Receiver(ctx, session); err != nil || !kept.Busy {
		t.Fatal("lost the work of another sandbox", kept, err)
	}
	for _, reason := range []string{store.FailureOutOfMemory, ""} {
		if err := s.LoseActivity(ctx, session, first.SandboxUID, reason); err != nil {
			t.Fatal(err)
		}
	}
	if got := rows(t, s.database, "select concat_ws(' ', state, stop_reason) from session_work"); got[0] != "unknown out_of_memory" {
		t.Fatal(got)
	}

	id, from, grant := s.prepareActivity(session)
	// Until the turn starts, every attempt needs a fresh harness.
	if ready, fresh, err := s.PrepareSession(ctx, id, s.writer, grant.SandboxUID, []byte("same")); err != nil || !ready || !fresh {
		t.Fatal(ready, fresh, err)
	}
	if _, err := s.GrantTurn(ctx, s.writer, from, grant, time.Minute); err != nil {
		t.Fatal(err)
	}
	// The harness can reach its servers before it reports the session.
	if caller, err := s.SandboxCaller(ctx, session); err != nil || caller.Parent != id {
		t.Fatal(caller, err)
	}
	turn, err := s.FollowTurn(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	next := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	turn.Checkpoint, _, err = s.StartTurnRecord(ctx, s.writer, turn.Checkpoint, store.TurnProgress{Through: 1, LastOutput: 1, GeneratedBytes: 100, SessionStream: &next}, nil)
	if err != nil {
		t.Fatal(err)
	}
	r = s.saveActivity(s.claimActivity(session), activity(next, 1, 1, id, "subagent.update", `{"sessionId":"child","state":{"state":"running"}}`))
	if err := s.finishActivity(turn, r.SessionPosition); err != nil {
		t.Fatal(err)
	}
	last, _, _ := s.prepareActivity(session)
	if ready, fresh, err := s.PrepareSession(ctx, last, s.writer, grant.SandboxUID, []byte("same")); err != nil || !ready || fresh {
		t.Fatal("replaced a harness that is followed", ready, fresh, err)
	}
}

func TestSessionExpiresWithItsWork(t *testing.T) {
	t.Parallel()
	s := open(t)
	session := s.session()
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	turn := s.startActivity(session, pos)
	r := s.saveActivity(s.claimActivity(session), activity(pos, 1, 1, turn.ID, "subagent.update", `{"sessionId":"child","state":{"state":"running"}}`))
	if _, err := s.ExpireSession(ctx, session, time.Now()); !errors.Is(err, store.ErrSessionBusy) {
		t.Fatal("expired during a turn", err)
	}
	if err := s.finishActivity(turn, r.SessionPosition); err != nil {
		t.Fatal(err)
	}
	if ended, err := s.ExpireSession(ctx, session, time.Now()); err != nil || ended.EndedAt == nil {
		t.Fatal(ended.EndedAt, err)
	}
	if got := rows(t, s.database, "select state from session_work"); got[0] != "unknown" {
		t.Fatal(got)
	}
}

func TestWorkToldAfterItsTurnSettled(t *testing.T) {
	t.Parallel()
	s := open(t)
	session := s.session()
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	first := s.startActivity(session, pos)
	r := s.saveActivity(s.claimActivity(session), activity(pos, 1, 1, first.ID, "subagent.update", `{"sessionId":"child","state":{"state":"running"}}`))
	if err := s.finishActivity(first, r.SessionPosition); err != nil {
		t.Fatal(err)
	}
	second := s.startActivity(session, r.SessionPosition)
	r = s.saveActivity(r, activity(pos, 2, 1, first.ID, "subagent.update", `{"sessionId":"child","state":{"state":"idle"}}`))
	r = s.saveActivity(r, activity(pos, 3, 3, first.ID, "terminal.update", `{"terminalId":"shell","command":"serve"}`))
	r = s.saveActivity(r, activity(pos, 4, 3, first.ID, "terminal.output", `{"terminalId":"shell","data":"YQ=="}`))
	if !r.Busy {
		t.Fatal(r)
	}
	if got := rows(t, s.database, "select concat_ws('/', turn_id, events, settled) from session_generation order by events"); len(got) != 2 ||
		got[0] != fmt.Sprintf("%s/2/t", first.ID) && got[1] != fmt.Sprintf("%s/2/t", first.ID) || !strings.Contains(strings.Join(got, " "), fmt.Sprintf("%s/2/f", second.ID)) {
		t.Fatal(got)
	}
}

func TestOutputLeavesRoomForTheRest(t *testing.T) {
	t.Parallel()
	s := open(t)
	session := s.session()
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	turn := s.startActivity(session, pos)
	tell := func(seq int64, work int, name, data string) store.ActivityEvent {
		return activity(pos, seq, work, turn.ID, name, data)
	}
	printed := func(seq int64, bytes int) store.ActivityEvent {
		return tell(seq, 1, "terminal.output", `{"terminalId":"server","data":"`+strings.Repeat("YQ==", bytes/4)+`"}`)
	}
	r := s.saveActivity(s.claimActivity(session),
		tell(1, 1, "terminal.update", `{"terminalId":"server","command":"serve"}`), printed(2, 40),
		tell(3, 3, "subagent.update", `{"sessionId":"child","state":{"state":"running"}}`))
	if err := s.finishActivity(turn, r.SessionPosition); err != nil {
		t.Fatal(err)
	}
	truncated := func(want string) {
		t.Helper()
		if got := rows(t, s.database, "select concat_ws('/', coalesce(terminal_id, child), output_truncated, state) from session_work order by start_seq"); strings.Join(got, " ") != want {
			t.Fatalf("work = %v, want %s", got, want)
		}
	}
	truncated("server/f/running child/f/running")

	// Once some output is left out, a shorter piece that fits is not kept
	// either: it would follow a gap.
	storetest.Exec(t, s.database, "update session_generation set bytes = $1", store.MaxTurnBytes*3/4-1000)
	r = s.saveActivity(r, printed(4, 2000), printed(5, 40))
	truncated("server/t/running child/f/running")
	used := rows(t, s.database, "select concat_ws('/', events, bytes) from session_generation")
	next := s.another()
	r = next.claimActivity(session)
	r = next.saveActivity(r, printed(6, 40), tell(7, 1, "terminal.update", `{"terminalId":"server","output":{"data":"YQ=="}}`))
	if got := rows(t, s.database, "select concat_ws('/', events, bytes) from session_generation"); got[0] != used[0] {
		t.Fatalf("charged for what is not kept: %v, had %v", got, used)
	}
	// What else is told is kept: another command, whose output does not fit
	// from the start, what the subagent says and asks, and how all ends.
	storetest.Exec(t, s.database, "update session_generation set bytes = $1", store.MaxTurnBytes*3/4)
	r = next.saveActivity(r,
		tell(8, 8, "terminal.update", `{"terminalId":"late","command":"build","output":{"data":"YQ=="}}`),
		tell(9, 3, "message.delta", `{"text":"`+strings.Repeat("a", 2000)+`"}`),
		tell(10, 3, "approval.requested", `{"id":"10","options":[{"id":"once"}]}`))
	truncated("server/t/running child/f/running late/t/running")
	r = next.saveActivity(r,
		tell(11, 1, "terminal.update", `{"terminalId":"server","exitStatus":{"exitCode":0},"output":{"data":"YQ=="}}`),
		tell(12, 8, "terminal.update", `{"terminalId":"late","exitStatus":{"exitCode":1}}`),
		tell(13, 3, "approval.resolved", `{"id":"10","outcome":"cancelled"}`),
		tell(14, 3, "subagent.update", `{"sessionId":"child","state":{"state":"idle"}}`))
	truncated("server/t/idle child/f/idle late/t/idle")
	if r.Busy || r.Through != 14 {
		t.Fatal(r)
	}
	if got := rows(t, s.database, `select string_agg(seq::text, ' ' order by seq) from session_events`); got[0] != "1 2 3 8 9 10 11 12 13 14" {
		t.Fatal(got)
	}
	for seq, work := range map[int64]int64{8: 8, 11: 1} {
		events, _, err := s.WorkEvents(ctx, store.ActivityID{Session: session, Stream: pos.ID, Seq: work}, seq-1, false, 1, anySize)
		if err != nil || len(events) != 1 || events[0].Seq != seq || strings.Contains(string(events[0].Data), "YQ==") {
			t.Fatal(events, err)
		}
	}
}

func TestWorkNamedWithNUL(t *testing.T) {
	t.Parallel()
	s := open(t)
	session := s.session()
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	turn := s.startActivity(session, pos)
	s.saveActivity(s.claimActivity(session),
		activity(pos, 1, 1, turn.ID, "terminal.update", `{"terminalId":"job","command":"printf 'a\u0000b' \\u0000"}`),
		activity(pos, 2, 2, turn.ID, "subagent.update", `{"sessionId":"child","title":"a\u0000b","description":"\u0000","state":{"state":"running"}}`),
		activity(pos, 3, 2, turn.ID, "message.delta", `{"text":"a\u0000b"}`),
		activity(pos, 4, 2, turn.ID, "subagent.update", `{"sessionId":"child","state":{"state":"idle","stopReason":"a\u0000b"}}`))
	if got := rows(t, s.database, "select concat_ws('/', title, description, stop_reason) from session_work order by start_seq"); strings.Join(got, " ") != `printf 'ab' \u0000 ab//ab` {
		t.Fatal(got)
	}
}

func TestFollowUpUsage(t *testing.T) {
	t.Parallel()
	s := open(t)
	session := s.session()
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	turn := s.startActivity(session, pos)
	r := s.claimActivity(session)
	used := func(want string) {
		t.Helper()
		for _, table := range []string{"sessions", "agent_usage"} {
			got := rows(t, s.database, "select concat_ws('/', total_tokens, input_tokens, output_tokens, thought_tokens, cached_read_tokens) from "+table)
			if strings.Join(got, " ") != want {
				t.Fatalf("%s = %v, want %s", table, got, want)
			}
		}
	}
	if _, err := s.FinishTurnRecord(ctx, s.writer, turn.Checkpoint, &store.TurnProgress{Through: 2, LastOutput: 1, GeneratedBytes: 200, SessionStream: &pos},
		store.Outcome{StopReason: "end_turn", Usage: &store.Usage{TotalTokens: 18, InputTokens: 11, OutputTokens: 7}}); err != nil {
		t.Fatal(err)
	}
	used("18/11/7")
	r = s.saveActivity(r,
		activity(pos, 1, 1, uuid.Nil, "parent.running", `{}`),
		activity(pos, 2, 1, uuid.Nil, "parent.idle", `{"stopReason":"end_turn","usage":{"total_tokens":30,"input_tokens":20,"output_tokens":10,"cached_read_tokens":5}}`))
	used("48/31/17/5")
	// A harness need not report it.
	s.saveActivity(r,
		activity(pos, 3, 3, uuid.Nil, "parent.running", `{}`),
		activity(pos, 4, 3, uuid.Nil, "parent.idle", `{"stopReason":"cancelled"}`))
	used("48/31/17/5")

	// So do the statistics of the time, where a follow-up is no request.
	hourAgo := time.Now().Add(-time.Hour)
	stats, err := s.SessionStats(ctx, []uuid.UUID{turn.AgentID}, store.StatsScope{Since: &hourAgo})
	if err != nil || len(stats.Agents) != 1 {
		t.Fatal(stats, err)
	}
	if got := stats.Agents[0].Asked; got.Tokens != 48 || got.Inputs != 31 || got.Outputs != 17 || got.Cached != 5 || got.Requests != 2 || got.Reported != 1 {
		t.Errorf("SessionStats = %+v, want 48 tokens, and 1 of 2 requests that told it", got)
	}
}

func TestIdleCountsFromTheEndOfWork(t *testing.T) {
	t.Parallel()
	s := open(t)
	session := s.session()
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	turn := s.startActivity(session, pos)
	r := s.saveActivity(s.claimActivity(session), activity(pos, 1, 1, turn.ID, "subagent.update", `{"sessionId":"child","state":{"state":"running"}}`))
	if err := s.finishActivity(turn, r.SessionPosition); err != nil {
		t.Fatal(err)
	}
	storetest.Age(t, s.database, time.Hour, turn.ID)
	s.saveActivity(r, activity(pos, 2, 1, turn.ID, "subagent.update", `{"sessionId":"child","state":{"state":"idle"}}`))
	storetest.Exec(t, s.database, "update session_receivers set tail_until = now()")
	if idle, err := s.IdleSandboxes(ctx, 10); err != nil || len(idle) != 1 || idle[0].Idle > time.Minute {
		t.Fatal(idle, err)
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

// What a harness tells of its session, before a prompt or just after it, is no
// work that it may go on with.
func TestSessionToldBetweenPrompts(t *testing.T) {
	t.Parallel()
	for name, data := range map[string]string{
		"session.update": `{"title":"Greetings"}`,
		"context.update": `{"used":18342,"size":258400}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := open(t)
			session := s.session()
			pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
			first := s.startActivity(session, pos)
			r := s.saveActivity(s.claimActivity(session), activity(pos, 1, 0, uuid.Nil, name, data))
			if caller, err := s.SandboxCaller(ctx, session); err != nil || caller.Parent != first.ID {
				t.Error("a request of the turn has another parent", caller, err)
			}
			if err := s.finishActivity(first, r.SessionPosition); err != nil {
				t.Fatal(err)
			}
			r = s.saveActivity(r, activity(pos, 2, 0, uuid.Nil, name, data))
			if _, _, err := s.RunningProvider(ctx, session); !errors.Is(err, store.ErrNotFound) {
				t.Error("a request of no turn was allowed", err)
			}
			id, _, grant := s.prepareActivity(session)
			if ok, _, err := s.PrepareSession(ctx, id, s.writer, grant.SandboxUID, []byte("different")); err != nil || !ok {
				t.Error("the next turn waits to replace the harness", ok, err)
			}
			if retired, err := s.RetireReceiver(ctx, r); err != nil || !retired {
				t.Error("the receiver stays", retired, err)
			}
		})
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
	if got := rows(t, s.database, "select count(*) from session_generation where not settled"); got[0] != "0" {
		t.Error("unsettled generation", got)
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
	if ready, _, err := s.PrepareSession(ctx, id, s.writer, turn.SandboxUID, []byte("same")); err != nil || ready {
		t.Fatal("next prompt could replace the missing prefix", ready, err)
	}
	s.saveActivity(stale, activity(pos, 1, 1, turn.ID, "subagent.update", `{"sessionId":"child","state":{"state":"running"}}`))
	if ready, _, err := s.PrepareSession(ctx, id, s.writer, turn.SandboxUID, []byte("same")); err != nil || !ready {
		t.Fatal("confirmed child should allow a concurrent prompt", ready, err)
	}
}

func TestTerminalActivity(t *testing.T) {
	t.Parallel()
	s := open(t)
	owner := store.Person{Issuer: "local", Subject: "alice"}
	session := s.sessionAs(owner)
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	turn := s.startActivity(session, pos)
	r := s.claimActivity(session)
	start := activity(pos, 1, 1, turn.ID, "terminal.update", `{"terminalId":"job","command":"build","capabilities":{"cancel":{}}}`)
	r = s.saveActivity(r, start)
	if !r.Busy {
		t.Fatal("no active terminal")
	}
	if err := s.finishActivity(turn, r.SessionPosition); err != nil {
		t.Fatal(err)
	}
	if idle, err := s.IdleSandboxes(ctx, 10); err != nil || len(idle) != 0 {
		t.Fatal(idle, err)
	}
	body := activity(pos, 2, 1, turn.ID, "terminal.output", `{"terminalId":"job","data":"b2s="}`)
	r = s.saveActivity(r, body)
	if _, _, err := s.RunningProvider(ctx, session); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("the terminal alone must not authorize model requests", err)
	}
	id := store.ActivityID{Session: session, Stream: pos.ID, Seq: 1}
	if err := s.CancelWork(ctx, id, owner, false, time.Minute); err != nil {
		t.Fatal(err)
	}
	before, err := s.ActivityCommands(ctx, r)
	if err != nil || len(before) != 1 {
		t.Fatal(before, err)
	}
	if err := s.CancelWork(ctx, id, owner, false, time.Hour); err != nil {
		t.Fatal(err)
	}
	other := s.another()
	next := other.claimActivity(session)
	if pending, err := other.ActivityCommands(ctx, next); err != nil || len(pending) != 1 || pending[0] != before[0] || pending[0].Seq != 1 {
		t.Fatal(pending, err)
	}
	second := s.startActivity(session, r.SessionPosition)
	if caller, err := s.SandboxCaller(ctx, session); err != nil || caller.Parent != uuid.Nil {
		t.Fatal("attributed a possible terminal call to the next prompt", caller, err)
	}
	exit := activity(pos, 3, 1, turn.ID, "terminal.update", `{"terminalId":"job","exitStatus":{}}`)
	for _, bad := range []store.ActivityEvent{
		activity(pos, 3, 1, second.ID, exit.Name, `{"terminalId":"job","exitStatus":{}}`),
		activity(pos, 3, 1, turn.ID, exit.Name, `{"terminalId":"other","exitStatus":{}}`),
	} {
		if _, err := other.SaveActivity(ctx, next, []store.ActivityEvent{bad}); !errors.Is(err, store.ErrChanged) {
			t.Fatalf("accepted another terminal's exit: %v", err)
		}
	}
	next = other.saveActivity(next, exit)
	if next.Busy {
		t.Fatal("terminal exit did not release work")
	}
	if got := rows(t, s.database, `select title from session_work where state='idle' and stop_reason is null and ended_at is not null and not cancellable`); len(got) != 1 || got[0] != "build" {
		t.Fatal(got)
	}
	// Later child updates can refresh tail_until. They must not restart
	// the ambiguity window of an old terminal exit.
	storetest.Exec(t, s.database, "update session_work set ended_at=now()-interval '1 minute'")
	next = other.saveActivity(next, activity(pos, 4, 4, second.ID, "subagent.update", `{"sessionId":"child","state":{"state":"running"}}`))
	if err := s.finishActivity(second, next.SessionPosition); err != nil {
		t.Fatal(err)
	}
	if caller, err := s.SandboxCaller(ctx, session); err != nil || caller.Parent != second.ID {
		t.Fatal("old exit prevents single child attribution", caller, err)
	}
}

func TestParentFollowUpWhileQuiet(t *testing.T) {
	t.Parallel()
	s := open(t)
	alice := store.Person{Issuer: "local", Subject: "alice"}
	session := s.sessionAs(alice)
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	first := s.startActivity(session, pos)
	r := s.saveActivity(s.claimActivity(session), activity(pos, 1, 1, first.ID, "terminal.update", `{"terminalId":"job"}`))
	if err := s.finishActivity(first, r.SessionPosition); err != nil {
		t.Fatal(err)
	}
	s.saveActivity(r, activity(pos, 2, 1, first.ID, "terminal.update", `{"terminalId":"job","exitStatus":{}}`))
	// The model can be called before parent.running arrives. A second
	// credential lookup for the same request must not restart the wait.
	if err := s.AwaitModel(ctx, session); err != nil {
		t.Fatal(err)
	}
	until := func() string { return rows(t, s.database, "select model_until from session_receivers")[0] }
	deadline := until()
	other := s.another()
	if err := other.AwaitModel(ctx, session); err != nil || until() != deadline {
		t.Fatal("model wait renewed", err)
	}
	storetest.Exec(t, s.database, "update session_receivers set tail_until=now()-interval '1 minute'")
	current := other.claimActivity(session)
	if current.Busy || current.Retirable {
		t.Fatal("expected only a pending response", current)
	}
	// The harness can send a failed request again, but not delegate.
	if origin, _, err := other.RunningProvider(ctx, session); err != nil || origin.Owner != alice || origin.TurnID != uuid.Nil {
		t.Fatal("refused a retry of the model request", origin, err)
	}
	if caller, err := other.SandboxCaller(ctx, session); err != nil || caller.Parent != uuid.Nil {
		t.Fatal("model wait authorized delegation", caller, err)
	}
	if retired, err := other.RetireReceiver(ctx, current); err != nil || retired {
		t.Fatal("retired before the first model response", retired, err)
	}
	if until, err := s.BeginSandboxSleep(ctx, session, first.SandboxUID, time.Minute); err != nil || !until.IsZero() {
		t.Fatal("sleep before the first model response", until, err)
	}
	if got := rows(t, s.database, "select session_id::text from held_worker_places"); len(got) != 1 || got[0] != session.String() {
		t.Fatal("worker released before the first model response", got)
	}
	current = other.saveActivity(current, activity(pos, 3, 3, uuid.Nil, "parent.running", "{}"))
	storetest.Exec(t, s.database, "update session_receivers set tail_until=now()-interval '1 minute'")
	current = other.claimActivity(session)
	if !current.Busy || current.Retirable {
		t.Error("parent no longer protected", current)
	}
	if origin, _, err := other.RunningProvider(ctx, session); err != nil || origin.Owner != alice || origin.TurnID != uuid.Nil {
		t.Error("parent provider", origin, err)
	}
	if caller, err := other.SandboxCaller(ctx, session); err != nil || caller.Parent != uuid.Nil {
		t.Error("ambiguous parent", caller, err)
	}
	if until, err := s.BeginSandboxSleep(ctx, session, first.SandboxUID, time.Minute); err != nil || !until.IsZero() {
		t.Error("sleep during parent response", until, err)
	}
	if retired, err := other.RetireReceiver(ctx, current); err != nil || retired {
		t.Fatal("retired during parent response", retired, err)
	}
	id, _, grant := s.prepareActivity(session)
	if ok, _, err := s.PrepareSession(ctx, id, s.writer, grant.SandboxUID, []byte("different")); err != nil || ok {
		t.Fatal("replaced active harness", ok, err)
	}
	current = other.saveActivity(current, activity(pos, 4, 3, uuid.Nil, "message.delta", `{"text":"late"}`), activity(pos, 5, 3, uuid.Nil, "parent.idle", "{}"))
	if current.Busy || current.Through != 5 {
		t.Fatal(current)
	}
	storetest.Exec(t, s.database, "update session_receivers set tail_until=now()")
	if ok, _, err := s.PrepareSession(ctx, id, s.writer, grant.SandboxUID, []byte("different")); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if retired, err := other.RetireReceiver(ctx, current); err != nil || !retired {
		t.Fatal(retired, err)
	}
}

func TestModelRetryBesideTerminal(t *testing.T) {
	t.Parallel()
	s := open(t)
	session := s.sessionAs(store.Person{Issuer: "local", Subject: "alice"})
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	turn := s.startActivity(session, pos)
	r := s.saveActivity(s.claimActivity(session),
		activity(pos, 1, 1, turn.ID, "terminal.update", `{"terminalId":"job"}`),
		activity(pos, 2, 2, turn.ID, "terminal.update", `{"terminalId":"server"}`))
	if err := s.finishActivity(turn, r.SessionPosition); err != nil {
		t.Fatal(err)
	}
	s.saveActivity(r, activity(pos, 3, 1, turn.ID, "terminal.update", `{"terminalId":"job","exitStatus":{}}`))
	if err := s.AwaitModel(ctx, session); err != nil {
		t.Fatal(err)
	}
	storetest.Exec(t, s.database, "update session_receivers set tail_until=now()")
	if origin, _, err := s.RunningProvider(ctx, session); err != nil || origin.TurnID != uuid.Nil {
		t.Fatal("refused a retry of the model request", origin, err)
	}
	storetest.Exec(t, s.database, "update session_receivers set model_until=now()")
	if _, _, err := s.RunningProvider(ctx, session); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("the other terminal must not authorize model requests", err)
	}
}

func TestParentModelWaitExpires(t *testing.T) {
	t.Parallel()
	s := open(t)
	session := s.sessionAs(store.Person{Issuer: "local", Subject: "alice"})
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	first := s.startActivity(session, pos)
	r := s.saveActivity(s.claimActivity(session), activity(pos, 1, 1, first.ID, "terminal.update", `{"terminalId":"job"}`))
	if err := s.finishActivity(first, r.SessionPosition); err != nil {
		t.Fatal(err)
	}
	s.saveActivity(r, activity(pos, 2, 1, first.ID, "terminal.update", `{"terminalId":"job","exitStatus":{}}`))
	if err := s.AwaitModel(ctx, session); err != nil {
		t.Fatal(err)
	}
	storetest.Exec(t, s.database, "update session_receivers set tail_until=now()")
	second := s.startActivity(session, s.claimActivity(session).SessionPosition)
	if origin, err := s.SandboxCaller(ctx, session); err != nil || origin.Parent != uuid.Nil {
		t.Fatal("attributed follow-up to new prompt", origin, err)
	}
	r = s.claimActivity(session)
	if err := s.finishActivity(second, r.SessionPosition); err != nil {
		t.Fatal(err)
	}
	if retired, err := s.RetireReceiver(ctx, r); err != nil || retired {
		t.Fatal("next prompt lost the wait", retired, err)
	}
	storetest.Exec(t, s.database, "update session_receivers set model_until=now()")
	if _, _, err := s.RunningProvider(ctx, session); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("credential access outlived the model wait", err)
	}
	if retired, err := s.RetireReceiver(ctx, r); err != nil || !retired {
		t.Fatal("unbounded model wait", retired, err)
	}
}

func TestParentFollowUpWithdrawal(t *testing.T) {
	t.Parallel()
	s := open(t)
	alice := store.Person{Issuer: "local", Subject: "alice"}
	session := s.sessionAs(alice)
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	first := s.startActivity(session, pos)
	if err := s.finishActivity(first, pos); err != nil {
		t.Fatal(err)
	}
	r := s.saveActivity(s.claimActivity(session),
		activity(pos, 1, 1, uuid.Nil, "parent.running", "{}"),
		activity(pos, 2, 1, uuid.Nil, "approval.requested", `{"id":"2","options":[{"id":"once"}]}`),
		activity(pos, 3, 1, uuid.Nil, "parent.idle", "{}"))
	// Idle alone leaves the question open across a handoff.
	storetest.Exec(t, s.database, "update session_receivers set tail_until=now()")
	other := s.another()
	r = other.claimActivity(session)
	if !r.Busy || r.Retirable {
		t.Fatal("lost pending permission", r)
	}
	if room, err := other.HasWorkerRoom(ctx, alice, uuid.New(), 1); err != nil || room {
		t.Fatal("unsettled permission released worker", room, err)
	}
	if until, err := other.BeginSandboxSleep(ctx, session, first.SandboxUID, time.Minute); err != nil || !until.IsZero() {
		t.Fatal("slept with pending permission", until, err)
	}
	// An answer can be recorded before the withdrawal reaches the new writer.
	id := store.ActivityID{Session: session, Stream: pos.ID, Seq: 2}
	if err := s.AnswerActivity(ctx, id, alice, "once", time.Minute); err != nil {
		t.Fatal(err)
	}
	r = other.saveActivity(r, activity(pos, 4, 0, uuid.Nil, "approval.resolved", `{"id":"2","outcome":"cancelled"}`))
	if r.Busy {
		t.Fatal(r)
	}
	if err := s.AnswerActivity(ctx, id, alice, "once", time.Minute); !errors.Is(err, store.ErrChanged) {
		t.Fatal("late answer", err)
	}
	if commands, err := other.ActivityCommands(ctx, r); err != nil || len(commands) != 0 {
		t.Fatal(commands, err)
	}
	storetest.Exec(t, s.database, "update session_receivers set tail_until=now()")
	if retired, err := other.RetireReceiver(ctx, r); err != nil || !retired {
		t.Fatal(retired, err)
	}
	if room, err := other.HasWorkerRoom(ctx, alice, uuid.New(), 1); err != nil || !room {
		t.Fatal("worker still held", room, err)
	}
	if until, err := other.BeginSandboxSleep(ctx, session, first.SandboxUID, time.Minute); err != nil || until.IsZero() {
		t.Fatal("sleep blocked", until, err)
	}
}

// body is a piece of a body of the session's stream.
func bodyPiece(seq int64, id string, start int, text string) store.ActivityEvent {
	data, _ := json.Marshal(map[string]any{"body": id, "start": start, "text": text})
	return store.ActivityEvent{Seq: seq, Name: turnrecord.BodyPiece, Body: data}
}

// naming adds the bodies to the event, as the runner does beside its data.
func naming(e store.ActivityEvent, bodies ...v1.Body) store.ActivityEvent {
	named, _ := json.Marshal(bodies)
	e.Body = json.RawMessage(strings.TrimSuffix(string(e.Body), "}") + `,"bodies":` + string(named) + `}`)
	return e
}

// What is long comes ahead of the event that names it, also where another
// Supervisor goes on with the stream, and only a reader takes it.
func TestSessionBodies(t *testing.T) {
	t.Parallel()
	s := open(t)
	session := s.session()
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	turn := s.startActivity(session, pos)
	if err := s.finishActivity(turn, pos); err != nil {
		t.Fatal(err)
	}
	picture := strings.Repeat("iVBOR", 40_000)
	half := len(picture)/2 + 1
	ref := v1.Body{At: "/content/0/data", ID: "2", End: int64(len(picture)), SHA256: "ab"}
	same := ref
	same.At = "/output/data"
	again := v1.Body{At: "/content/data", ID: "2", End: 5}
	s.saveActivity(s.claimActivity(session), activity(pos, 1, 1, uuid.Nil, "parent.running", "{}"),
		bodyPiece(2, "2", 0, picture[:half]))
	other := s.another()
	other.saveActivity(other.claimActivity(session), bodyPiece(3, "2", half, picture[half:]),
		naming(activity(pos, 4, 1, uuid.Nil, "tool.update", `{"id":"t","output":{"data":""},"content":[{"type":"image","data":""}]}`), ref, same),
		naming(activity(pos, 5, 1, uuid.Nil, "message.delta", `{"content":{"type":"image","data":""}}`), again),
		bodyPiece(6, "6", 0, "not named yet"))
	response := store.ActivityID{Session: session, Stream: pos.ID, Seq: 1}
	var read int
	listed, more, err := s.WorkEvents(ctx, response, 0, false, 10, func(bytes int) error { read = bytes; return nil })
	if err != nil || more || len(listed) != 3 || read > 2000 || !slices.Equal(listed[1].Bodies, []v1.Body{ref, same}) || !slices.Equal(listed[2].Bodies, []v1.Body{again}) {
		t.Fatalf("listed %+v in %d bytes: %v", listed, read, err)
	}
	works, err := s.Responses(ctx, session, []uuid.UUID{turn.ID}, uuid.Max, 1)
	if err != nil || len(works) != 1 {
		t.Fatal(works, err)
	}
	last, err := s.LastEvents(ctx, session, works, func(bytes int) error { read = bytes; return nil })
	if err != nil || len(last[works[0].ID]) != 3 || read > 2000 || !slices.Equal(last[works[0].ID][1].Bodies, []v1.Body{ref, same}) || last[works[0].ID][0].Bodies != nil {
		t.Fatalf("the last events are %+v in %d bytes: %v", last, read, err)
	}
	for _, span := range [][2]int64{{0, 5}, {int64(half) - 1, int64(half) + 1}, {0, ref.End}} {
		if got, err := s.WorkBody(ctx, session, pos.ID, "2", span[0], span[1]); err != nil || string(got) != picture[span[0]:span[1]] {
			t.Errorf("read %v: %d bytes, %v", span, len(got), err)
		}
	}
	for _, stream := range []uuid.UUID{uuid.New(), pos.ID} {
		if _, err := s.WorkBody(ctx, session, stream, "2", 0, ref.End+1); !errors.Is(err, store.ErrBodyGone) {
			t.Errorf("read more than there is: %v", err)
		}
	}
	// The sandbox is gone. Nothing will name the last body.
	storetest.Exec(t, s.database, "update session_receivers set listening = false")
	storetest.Exec(t, s.database, "select aviary_lose_activity($1, null)", session)
	if got := rows(t, s.database, "select distinct body from session_bodies"); fmt.Sprint(got) != "[2]" {
		t.Fatalf("bodies = %v", got)
	}
	if _, err := s.EndSession(ctx, session, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	if got := rows(t, s.database, "select count(*) from session_bodies"); got[0] != "0" {
		t.Fatalf("%s segments are left", got[0])
	}
}

// Long results that have no room are gone, but not that there were some. What
// else the work tells is stored, and so is a result that is short.
func TestResultsLeaveRoomForTheRest(t *testing.T) {
	t.Parallel()
	s := open(t)
	session := s.session()
	pos := store.SessionPosition{ID: uuid.New(), Harness: uuid.New()}
	turn := s.startActivity(session, pos)
	r := s.saveActivity(s.claimActivity(session), activity(pos, 1, 1, turn.ID, "subagent.update", `{"sessionId":"child","state":{"state":"running"}}`))
	if err := s.finishActivity(turn, r.SessionPosition); err != nil {
		t.Fatal(err)
	}
	const used = store.MaxTurnBytes*3/4 - 100_000
	storetest.Exec(t, s.database, "update session_generation set bytes = $1", used)
	storetest.Exec(t, s.database, "delete from session_events")
	tool := func(seq int64, id, body string, end int) store.ActivityEvent {
		return naming(activity(pos, seq, 1, turn.ID, "tool.update", `{"id":"`+id+`","content":[{"type":"text","text":"`+id+`"}]}`),
			v1.Body{At: "/content/0/text", ID: body, End: int64(end)})
	}
	long := strings.Repeat("a", 60_000)
	r = s.saveActivity(r,
		bodyPiece(2, "2", 0, long), tool(3, "fits", "2", len(long)),
		bodyPiece(4, "4", 0, long), bodyPiece(5, "4", len(long), "the rest is short"), tool(6, "not", "4", len(long)+17),
		tool(7, "the start of it", "2", 5),
		bodyPiece(8, "8", 0, "short"), tool(9, "short", "8", 5),
		activity(pos, 10, 1, turn.ID, "approval.requested", `{"id":"10","options":[{"id":"once"}]}`))
	r = s.saveActivity(r, bodyPiece(11, "4", len(long)+17, "and more"), tool(12, "later", "4", len(long)+25),
		activity(pos, 13, 1, turn.ID, "subagent.update", `{"sessionId":"child","state":{"state":"idle"}}`))
	if r.Through != 13 {
		t.Fatal(r)
	}
	events, _, err := s.WorkEvents(ctx, store.ActivityID{Session: session, Stream: pos.ID, Seq: 1}, 1, false, 100, anySize)
	if err != nil {
		t.Fatal(err)
	}
	dropped := map[int64]bool{}
	for _, e := range events {
		for _, b := range e.Bodies {
			dropped[e.Seq] = b.Dropped
			if _, err := s.WorkBody(ctx, session, pos.ID, b.ID, 0, b.End); b.Dropped != errors.Is(err, store.ErrBodyGone) || !b.Dropped && err != nil {
				t.Errorf("event %d has %+v: %v", e.Seq, b, err)
			}
		}
	}
	if want := map[int64]bool{3: false, 6: true, 7: false, 9: false, 12: true}; len(events) != 7 || !maps.Equal(dropped, want) {
		t.Errorf("%d events without %v, want %v", len(events), dropped, want)
	}
	if got := rows(t, s.database, "select string_agg(body || '/' || start_byte, ' ' order by body, start_byte) from session_bodies"); got[0] != "2/0 8/0" {
		t.Errorf("stored %s", got[0])
	}
	// The work is charged for what is stored of it.
	if got := rows(t, s.database, `select (select bytes from session_generation) >= `+fmt.Sprint(used)+` + (select sum(octet_length(name) + octet_length(body)) from session_events) + (select sum(octet_length(data)) from session_bodies)`); got[0] != "true" {
		t.Error("the bodies are not charged")
	}
}
