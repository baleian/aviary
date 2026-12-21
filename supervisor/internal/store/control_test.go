package store_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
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
	active, err := st.DispatchedTurns(ctx)
	if err != nil || len(active) != 1 || !active[0].Quarantined {
		t.Fatalf("quarantine: %+v %v", active, err)
	}
	if _, err := st.SaveTurnCheckpoint(ctx, other.writer, stopped, progress(1, 1, nil)); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("old writer saved: %v", err)
	}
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
	replay, err := st.BeginTurnReplay(ctx, first, store.ReplayTarget{Through: 3}, &until)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.SetRecoveryDeadline(ctx, replay, nil); !errors.Is(err, store.ErrChanged) {
		t.Fatal("cleared during replay", err)
	}
	if _, _, err := st.CompleteTurnReplay(ctx, replay, false); !errors.Is(err, store.ErrChanged) {
		t.Fatal("skipped a suffix", err)
	}
	if _, err := st.BeginTurnReplay(ctx, replay, store.ReplayTarget{Through: 2}, nil); !errors.Is(err, store.ErrChanged) {
		t.Fatal("shortened range", err)
	}
	later := until.Add(time.Hour)
	next, err := st.BeginTurnReplay(ctx, replay, store.ReplayTarget{Through: 4}, &later)
	if err != nil {
		t.Fatal(err)
	}
	if clock := st.record(turn.ID).Clock; clock.Replay.Through != 4 || clock.Deadline == nil || !clock.Deadline.Equal(until) {
		t.Fatal("extended deadline", clock)
	}
	saved, err := st.SaveTurnCheckpoint(ctx, st.writer, next, progress(4, 1, nil))
	if err != nil {
		t.Fatal(err)
	}
	expired := until.Add(-time.Hour)
	prefix, err := st.BeginTurnReplay(ctx, saved, store.ReplayTarget{Through: 4}, &expired)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.CompleteTurnReplay(ctx, prefix, false); !errors.Is(err, store.ErrChanged) {
		t.Fatal("cleared expired replay", err)
	}
	ended, err := st.FinishTurnRecord(ctx, st.writer, prefix, nil, store.Outcome{Failure: store.Failure{Reason: store.FailureRunner, Message: "unverified"}})
	if err != nil || !ended.RecordIncomplete || ended.OutcomeUnknown {
		t.Fatalf("unverified replay = %+v, %v", ended, err)
	}
}

func TestTurnReplayTerminalPosition(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	active := store.ReplayTarget{Through: 2}
	end := store.ReplayTarget{Through: 3, Finished: true}
	first, err := st.BeginTurnReplay(ctx, turn.Checkpoint, active, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.BeginTurnReplay(ctx, first, store.ReplayTarget{Through: 2, Finished: true}, nil); !errors.Is(err, store.ErrChanged) {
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
	target, err := st.BeginTurnReplay(ctx, first, end, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, changed := range []store.ReplayTarget{{Through: 3}, {Through: 4}, {Through: 4, Finished: true}} {
		if _, err := st.BeginTurnReplay(ctx, target, changed, nil); !errors.Is(err, store.ErrChanged) {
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
