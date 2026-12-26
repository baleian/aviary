package store_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
	"aviary/supervisor/internal/turnrecord"
)

func TestRecoveryDeadlineSurvivesWriterChanges(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	first := turn.Checkpoint
	until := time.Now().Add(time.Minute).UTC().Truncate(time.Microsecond)
	saved, err := st.SetRecoveryDeadline(ctx, first, &until)
	if err != nil {
		t.Fatal(err)
	}
	other := st.another()
	current := other.claim(turn.ID, other.writer)
	if _, err := st.SetRecoveryDeadline(ctx, saved, nil); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("old writer cleared recovery: %v", err)
	}
	if _, _, err := st.StartTurnRecord(ctx, first.WriterID, saved, progress(1, 1, nil), nil); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("old writer changed readiness: %v", err)
	}
	seen, err := other.FollowTurn(ctx, turn.ID)
	if err != nil || seen.Clock.Deadline == nil || !seen.Clock.Deadline.Equal(until) {
		t.Fatalf("recovered clock: %+v, %v", seen.Clock, err)
	}
	later := until.Add(time.Hour)
	if _, err := other.SetRecoveryDeadline(ctx, current, &later); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("extended recovery: %v", err)
	}
	next, err := other.SetRecoveryDeadline(ctx, current, nil)
	if err != nil {
		t.Fatal(err)
	}
	past := until.Add(-time.Hour)
	next, err = other.SetRecoveryDeadline(ctx, next, &past)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.SetRecoveryDeadline(ctx, next, nil); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("cleared expired deadline: %v", err)
	}
	decision := store.StopDecision{Failure: store.Failure{Reason: store.FailureRunner, Message: "cannot recover"}, Deadline: until, ControlSeq: current.Revision()}
	if _, err := st.RequestStop(ctx, saved, decision); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("old writer stopped: %v", err)
	}
	stopped, err := other.RequestStop(ctx, next, decision)
	if err != nil {
		t.Fatal(err)
	}
	latest := st.claim(turn.ID, uuid.New())
	if err := other.QuarantineTurn(ctx, stopped); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("old writer quarantined: %v", err)
	}
	clock, err := st.TurnClock(ctx, turn.ID, latest.WriterID)
	if err != nil || clock.Deadline == nil || !clock.Deadline.Equal(until) || clock.StopControlSeq != decision.ControlSeq {
		t.Fatalf("lost stop across takeover: %+v %v", clock, err)
	}
	checkQuarantine := func(want bool) {
		t.Helper()
		turns, err := st.UnfinishedTurns(ctx)
		if err != nil || len(turns) != 1 || turns[0].Quarantined != want {
			t.Fatalf("unfinished turns = %+v, %v, want quarantined=%t", turns, err, want)
		}
	}
	checkQuarantine(false)
	if err := st.QuarantineTurn(ctx, latest); err != nil {
		t.Fatal(err)
	}
	checkQuarantine(true)
	if _, err := st.SaveTurnCheckpoint(ctx, other.writer, stopped, progress(1, 1, nil)); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("old writer saved: %v", err)
	}
}

// A turn whose stop nobody could confirm keeps neither its session nor the
// agent from ending. It is asked about more often then, as it ends with the
// session's sandbox.
func TestEndingWithAQuarantinedTurn(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	stopping, err := st.RequestStop(ctx, turn.Checkpoint, store.StopDecision{
		Failure:  store.Failure{Reason: store.FailureRunner, Message: "lost contact"},
		Deadline: time.Now().Add(time.Minute), ControlSeq: turn.Checkpoint.Revision(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.EndSession(ctx, turn.SessionID, ""); !errors.Is(err, store.ErrSessionBusy) {
		t.Fatalf("end while the turn stops: %v", err)
	}
	if err := st.QuarantineTurn(ctx, stopping); err != nil {
		t.Fatal(err)
	}
	checkRarely := func(want bool) {
		t.Helper()
		active, err := st.DispatchedTurns(ctx)
		if err != nil || len(active) != 1 || active[0].Rarely != want {
			t.Fatalf("dispatched turns = %+v, %v, want rarely=%t", active, err, want)
		}
	}
	checkRarely(true)
	behind := st.queue(turn.SessionID)
	if _, err := st.EndSession(ctx, turn.SessionID, ""); !errors.Is(err, store.ErrSessionBusy) {
		t.Fatalf("end with a queued turn: %v", err)
	}
	if _, _, err := st.CancelTurn(ctx, behind.ID, store.Person{}, ""); err != nil {
		t.Fatal(err)
	}
	ended, err := st.EndSession(ctx, turn.SessionID, "")
	if err != nil || ended.EndedAt == nil {
		t.Fatalf("ended session = %+v, %v", ended, err)
	}
	if got := st.turn(turn.ID); got.EndedAt != nil || !got.Quarantined {
		t.Fatalf("its turn = %+v", got)
	}
	checkRarely(false)
	if _, _, err := st.DeleteAgent(ctx, ended.AgentID); err != nil {
		t.Fatalf("delete the agent: %v", err)
	}
}

// A runner stops what it has of the turns before this one, so the number never
// passes a turn that has not ended.
func TestFirstUnfinished(t *testing.T) {
	t.Parallel()
	st := open(t)
	session, first := st.begin("opencode")
	check := func(want int) {
		t.Helper()
		if got, err := st.FirstUnfinished(ctx, session); err != nil || got != want {
			t.Fatalf("first unfinished turn = %d, %v, want %d", got, err, want)
		}
	}
	check(first.Seq)
	if _, _, err := st.CancelTurn(ctx, first.ID, store.Person{}, ""); err != nil {
		t.Fatal(err)
	}
	check(first.Seq + 1)
	running := st.running(session)
	behind := st.queue(session)
	check(running.Seq)
	st.end(running.ID, store.Outcome{})
	check(behind.Seq)
}

func TestTurnReplayDeadline(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	first, _, err := st.StartTurnRecord(ctx, st.writer, turn.Checkpoint, progress(1, 1, nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	until := time.Now().Add(time.Minute).Truncate(time.Microsecond)
	lost, err := st.SetRecoveryDeadline(ctx, first, &until)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := st.BeginTurnReplay(ctx, lost, store.ReplayTarget{Through: 3})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetRecoveryDeadline(ctx, replay, nil); !errors.Is(err, store.ErrChanged) {
		t.Fatal("cleared during replay", err)
	}
	if _, err := st.BeginTurnReplay(ctx, replay, store.ReplayTarget{Through: 2}); !errors.Is(err, store.ErrChanged) {
		t.Fatal("shortened range", err)
	}
	next, err := st.BeginTurnReplay(ctx, replay, store.ReplayTarget{Through: 4})
	if err != nil {
		t.Fatal(err)
	}
	saved, err := st.SaveTurnCheckpoint(ctx, st.writer, next, progress(4, 1, nil))
	if err != nil {
		t.Fatal(err)
	}
	if clock := st.record(turn.ID).Clock; clock.Replay.Through != 0 || clock.Deadline == nil || !clock.Deadline.Equal(until) {
		t.Fatal("moved deadline", clock)
	}
	if _, err := st.BeginTurnReplay(ctx, saved, store.ReplayTarget{Through: 4}); !errors.Is(err, store.ErrChanged) {
		t.Fatal("replayed what is saved", err)
	}
	settled, err := st.SetRecoveryDeadline(ctx, saved, nil)
	if err != nil || st.record(turn.ID).Clock.Deadline != nil {
		t.Fatal("still recovering", err)
	}
	expired := until.Add(-time.Hour)
	late, err := st.SetRecoveryDeadline(ctx, settled, &expired)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.BeginTurnReplay(ctx, late, store.ReplayTarget{Through: 5}); !errors.Is(err, store.ErrChanged) {
		t.Fatal("replayed after the deadline", err)
	}
}

// How long a turn has gone without progress does not count while a turn that
// it began goes on, and counts from the end of that one. A turn that can never
// go on, or only after the first, holds up nothing.
func TestStalledForWithCalledTurns(t *testing.T) {
	t.Parallel()
	const counted = 2 * time.Hour
	waits := func(st supervisor, called store.Turn) {
		st.dispatch()
		st.authorize(called.ID)
		st.request(called.ID, st.writer, turnrecord.ApprovalRequested, `{"id":"1","options":[{"id":"once"}]}`)
	}
	for _, c := range []struct {
		name string
		// arrange has the caller begin turns.
		arrange func(st supervisor, call func(target uuid.UUID) store.Turn)
		want    time.Duration
	}{
		{"none", func(supervisor, func(uuid.UUID) store.Turn) {}, counted},
		{"one that is next to run", func(_ supervisor, call func(uuid.UUID) store.Turn) { call(uuid.Nil) }, 0},
		{"one that runs", func(st supervisor, call func(uuid.UUID) store.Turn) {
			called := call(uuid.Nil)
			st.dispatch()
			st.authorize(called.ID)
		}, 0},
		{"one behind another turn", func(st supervisor, call func(uuid.UUID) store.Turn) {
			call(st.running(st.session()).SessionID)
		}, counted},
		{"one that asks a person", func(st supervisor, call func(uuid.UUID) store.Turn) {
			waits(st, call(uuid.Nil))
		}, counted},
		{"one that was answered", func(st supervisor, call func(uuid.UUID) store.Turn) {
			called := call(uuid.Nil)
			waits(st, called)
			if _, _, err := st.AnswerTurnRequest(ctx, called.ID, "1", choice("answer")); err != nil {
				st.t.Fatal(err)
			}
		}, 0},
		{"one whose stop is unconfirmed", func(st supervisor, call func(uuid.UUID) store.Turn) {
			called := call(uuid.Nil)
			st.dispatch()
			st.authorize(called.ID)
			storetest.Exec(st.t, st.database, "update turns set failure_reason = 'timed_out', control_deadline = now() - interval '1 second', stop_control_seq = 1 where id = $1", called.ID)
		}, counted},
		{"one that has ended", func(st supervisor, call func(uuid.UUID) store.Turn) {
			first, second := call(uuid.Nil), call(uuid.Nil)
			for _, called := range []store.Turn{first, second} {
				if _, _, err := st.CancelTurn(ctx, called.ID, store.Person{}, ""); err != nil {
					st.t.Fatal(err)
				}
			}
			storetest.Age(st.t, st.database, 3*time.Hour, first.ID)
			storetest.Age(st.t, st.database, 20*time.Minute, second.ID)
		}, 20 * time.Minute},
		{"one that ended before", func(st supervisor, call func(uuid.UUID) store.Turn) {
			called := call(uuid.Nil)
			if _, _, err := st.CancelTurn(ctx, called.ID, store.Person{}, ""); err != nil {
				st.t.Fatal(err)
			}
			storetest.Age(st.t, st.database, 3*time.Hour, called.ID)
		}, counted},
		{"one that runs among others", func(st supervisor, call func(uuid.UUID) store.Turn) {
			called := call(uuid.Nil)
			st.dispatch()
			st.authorize(called.ID)
			call(st.running(st.session()).SessionID)
		}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			st := open(t)
			caller := st.running(st.session())
			c.arrange(st, func(target uuid.UUID) store.Turn {
				st.t.Helper()
				in := store.Submission{SessionID: target, Delegation: caller.Delegate()}
				if target == uuid.Nil {
					in.AgentID = caller.AgentID
				}
				_, called, _, err := st.Submit(ctx, uuid.New(), in, store.Limits{})
				if err != nil {
					t.Fatal(err)
				}
				return called
			})
			stalled, err := st.StalledFor(ctx, caller.ID, counted)
			if err != nil || (stalled-c.want).Abs() > 10*time.Second {
				t.Fatalf("stalled for %v, %v, want %v", stalled, err, c.want)
			}
		})
	}
}

func TestTurnReplayTerminalPosition(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	active := store.ReplayTarget{Through: 2}
	end := store.ReplayTarget{Through: 3, Finished: true}
	first, err := st.BeginTurnReplay(ctx, turn.Checkpoint, active)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.BeginTurnReplay(ctx, first, store.ReplayTarget{Through: 2, Finished: true}); !errors.Is(err, store.ErrChanged) {
		t.Fatal("ended without appending an event", err)
	}
	outcome := store.Outcome{StopReason: "end_turn"}
	early := progress(2, 1, nil)
	if _, err := st.FinishTurnRecord(ctx, st.writer, first, &early, outcome); !errors.Is(err, store.ErrChanged) {
		t.Fatal("overwrote a non-terminal event", err)
	}
	incomplete := store.Outcome{StopReason: "end_turn", Incomplete: true}
	if _, err := st.FinishTurnRecord(ctx, st.writer, first, &early, incomplete); !errors.Is(err, store.ErrChanged) {
		t.Fatal("an incomplete record bypassed the terminal position", err)
	}
	target, err := st.BeginTurnReplay(ctx, first, end)
	if err != nil {
		t.Fatal(err)
	}
	for _, changed := range []store.ReplayTarget{{Through: 3}, {Through: 4}, {Through: 4, Finished: true}} {
		if _, err := st.BeginTurnReplay(ctx, target, changed); !errors.Is(err, store.ErrChanged) {
			t.Fatalf("changed terminal target to %+v: %v", changed, err)
		}
	}
	if _, _, err := st.StartTurnRecord(ctx, st.writer, target, progress(3, 3, nil), nil); !errors.Is(err, store.ErrChanged) {
		t.Fatal("started at terminal position", err)
	}
	started, _, err := st.StartTurnRecord(ctx, st.writer, target, progress(1, 1, nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveTurnCheckpoint(ctx, st.writer, started, progress(3, 2, nil)); !errors.Is(err, store.ErrChanged) {
		t.Fatal("checkpoint consumed terminal event", err)
	}
	unknown := store.Outcome{Unknown: true, Failure: store.Failure{Reason: store.FailureRunner}}
	if _, err := st.FinishTurnRecord(ctx, st.writer, started, &early, unknown); !errors.Is(err, store.ErrChanged) {
		t.Fatal("a stop advanced into an unverified suffix", err)
	}
	late := progress(4, 2, nil)
	if _, err := st.FinishTurnRecord(ctx, st.writer, started, &late, outcome); !errors.Is(err, store.ErrChanged) {
		t.Fatal("advanced past the end", err)
	}
	if s := st.record(turn.ID); s.Checkpoint != started || s.Clock.Replay != end {
		t.Fatal("lost terminal observation", s.Clock)
	}
	final := progress(3, 2, nil)
	if _, err := st.FinishTurnRecord(ctx, st.writer, started, &final, outcome); err != nil {
		t.Fatal(err)
	}
	if s := st.record(turn.ID); s.Clock.Replay != (store.ReplayTarget{}) || s.Turn.RecordIncomplete || s.Checkpoint.RecordedSeq != 3 {
		t.Fatal("wrong final checkpoint", s.Clock)
	}
}
