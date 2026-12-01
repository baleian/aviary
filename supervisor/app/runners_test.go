package app

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"aviary/supervisor/internal/driver"
)

// A cancel request can go to any Supervisor. The one that follows the turn
// tells the runner.
func TestCancel(t *testing.T) {
	t.Parallel()
	aviary := install(t)
	following := aviary.supervisor()
	session := following.session()
	accepted := following.send(session, "hello")
	runner := aviary.given(accepted.ID)
	// Started after the dispatch, so that the other Supervisor follows the
	// turn.
	asked := aviary.supervisor()
	runner.report(started("harness-session"))
	runner.report(said("one "))

	// The turn is asked to stop through either Supervisor, and the answers
	// wait for it to end.
	first := asked.cancelling(accepted.ID)
	runner.cancelled()
	cancelling := asked.turn(accepted.ID)
	if cancelling.State != "running" || cancelling.CancelRequestedAt == nil {
		t.Errorf("turn that was asked to stop = %+v, want it running with cancel_requested_at", cancelling)
	}
	again := following.cancelling(accepted.ID)
	// The second request is likely to wait for the turn too. One that comes
	// after the turn has ended has the same answer.
	time.Sleep(50 * time.Millisecond)
	runner.report(finished("cancelled", nil))
	for what, answer := range map[string]func() (turn, string, error){"the first request": first, "the request that came again": again} {
		if stopped, _, err := answer(); err != nil || stopped.State != "cancelled" || !stopped.CancelRequestedAt.Equal(*cancelling.CancelRequestedAt) {
			t.Errorf("%s to stop was answered with %+v, %v; want the cancelled turn, asked to stop when it first was", what, stopped, err)
		}
	}

	expected := []string{"turn.started", "message.delta", "turn.cancelled"}
	if events := asked.follow(accepted.ID); !slices.Equal(types(events), expected) {
		t.Errorf("event types = %v, want %v", types(events), expected)
	}
	// The record keeps what the agent said before it was stopped.
	record := asked.turn(accepted.ID)
	if said := items(t, record); record.State != "cancelled" || record.StopReason != "cancelled" || record.Failure != nil ||
		len(said) != 1 || said[0]["text"] != "one " {
		t.Errorf("cancelled turn = %+v, items %v", record, said)
	}
	if ended, _, err := asked.cancel(accepted.ID); err != nil || ended.State != "cancelled" {
		t.Errorf("cancel the cancelled turn = %+v, %v; want it as it is", ended, err)
	}
	if next := asked.send(session, "again"); next.Seq != 2 {
		t.Errorf("next turn seq = %d, want 2", next.Seq)
	}
}

// A turn that is cancelled after its dispatch, but before a runner has it, is
// never given to a runner.
func TestCancelBeforeTheRunnerHasTheTurn(t *testing.T) {
	t.Parallel()
	// The sandbox stays starting, so that the turn waits for it.
	aviary := install(t)
	aviary.service.Slow(true)
	s := aviary.supervisor()
	accepted := s.send(s.session(), "hello")
	eventually(t, soon, "turn is not running", func() bool { return s.turn(accepted.ID).State == "running" })
	if cancelled, _, err := s.cancel(accepted.ID); err != nil || cancelled.State != "cancelled" {
		t.Errorf("cancel before the runner has the turn = %+v, %v; want it cancelled", cancelled, err)
	}
	if events := s.follow(accepted.ID); !slices.Equal(types(events), []string{"turn.cancelled"}) {
		t.Errorf("events = %v, want only turn.cancelled", events)
	}
	if record := s.turn(accepted.ID); record.State != "cancelled" || record.Failure != nil || record.StartedAt != nil {
		t.Errorf("turn = %+v, want cancelled and never started", record)
	}
	if given := aviary.service.Given(); len(given) != 0 {
		t.Errorf("runners were given %v, want none", given)
	}
}

// A stopping Supervisor does not wait for its turns: it leaves them, and
// another Supervisor takes them over.
func TestStop(t *testing.T) {
	t.Parallel()
	// The other Supervisor finds the turn when it sweeps.
	aviary := install(t, func(config *driver.Config) { config.Sweep = 100 * time.Millisecond })
	stopping := aviary.supervisor()
	accepted := stopping.send(stopping.session(), "hello")
	runner := aviary.given(accepted.ID)
	runner.report(started("harness-session"))
	runner.report(said("one "))
	stream := receiving(t, stopping.over(stopping.agentWith(accepted.ID)).SubscribeToTask(context.Background(), &a2a.SubscribeToTaskRequest{ID: a2a.TaskID(accepted.ID)}))
	if read := items(t, turnOf(t, stream.task())); len(read) != 1 || read[0]["text"] != "one " {
		t.Errorf("the stream began with the items %v, want what the agent has said", read)
	}
	// Started after the dispatch, so that the stopping Supervisor follows
	// the turn.
	other := aviary.supervisor()

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		stopping.stop()
	}()
	select {
	case <-stopped:
	case <-time.After(soon):
		t.Fatal("Supervisor did not stop while a turn was running")
	}
	// The stopping Supervisor ends the stream, and the client follows the
	// turn at another.
	if err := stream.over(); err != nil {
		t.Errorf("the stream of the stopped Supervisor ended with %v", err)
	}
	if state := other.turn(accepted.ID).State; state != "running" {
		t.Errorf("turn state after stop = %s, want running", state)
	}

	// The other Supervisor continues from the recorded events.
	runner.report(said("two"))
	runner.report(finished("end_turn", nil))
	if all := other.follow(accepted.ID); !slices.Equal(types(all), []string{"turn.started", "message.delta", "message.delta", "turn.completed"}) {
		t.Errorf("events of the turn that the other Supervisor took over = %v", all)
	}
	if said := items(t, other.turn(accepted.ID)); len(said) != 1 || said[0]["text"] != "one two" {
		t.Errorf("turn items = %v", said)
	}
	if given := aviary.service.Given(); len(given) != 1 {
		t.Errorf("runners were given %v, want the turn once", given)
	}
}
