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
	if began, err := st.BeginWaiting(ctx, turn.ID, first.WriterID, 1, "late"); err != nil || began {
		t.Fatalf("old writer changed wait: %v %v", began, err)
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
	if err := st.QuarantineTurn(ctx, latest); err != nil {
		t.Fatal(err)
	}
	active, err := st.DispatchedTurns(ctx)
	if err != nil || len(active) != 1 || !active[0].Quarantined {
		t.Fatalf("quarantine: %+v %v", active, err)
	}
	if _, err := st.SaveTurnCheckpoint(ctx, other.writer, stopped, 1, 1, nil); !errors.Is(err, store.ErrChanged) {
		t.Fatalf("old writer saved: %v", err)
	}
}
