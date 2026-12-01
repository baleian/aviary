package app

import (
	"testing"
	"time"

	"aviary/supervisor/internal/driver"
	"aviary/supervisor/store"
)

// A Supervisor starts with every series at zero, so that rate() and increase()
// count the first event of each.
func TestMetricsStartAtZero(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	for _, series := range []string{
		`aviary_turns_followed{harness="codex"} 0`,
		`aviary_turns_ended_total{harness="opencode",reason="",state="completed"} 0`,
		`aviary_turns_ended_total{harness="opencode",reason="",state="cancelled"} 0`,
		`aviary_turns_ended_total{harness="opencode",reason="",state="expired"} 0`,
		`aviary_turns_ended_total{harness="codex",reason="sandbox_lost",state="failed"} 0`,
		`aviary_turns_ended_total{harness="codex",reason="runner_error",state="failed"} 0`,
		`aviary_turns_ended_total{harness="opencode",reason="attachment_failed",state="failed"} 0`,
		`aviary_turn_queue_duration_seconds_count{harness="opencode"} 0`,
		`aviary_turn_startup_duration_seconds_count{harness="opencode"} 0`,
		`aviary_turn_run_duration_seconds_count{harness="opencode",state="cancelled"} 0`,
		`aviary_turn_tokens_total{harness="codex",kind="cached_write"} 0`,
		`aviary_approval_wait_seconds_count{harness="codex",outcome="reject_always"} 0`,
		`aviary_messages_refused_total{reason="queue_full"} 0`,
		`aviary_messages_refused_total{reason="session_busy"} 0`,
		`aviary_secret_read_seconds_count{kind="scripted",outcome="failed"} 0`,
	} {
		if !s.exposes(series) {
			t.Errorf("metrics lack %s", series)
		}
	}
}

// Each Supervisor counts only its own work, so that the sums over all
// Supervisors match what happened.
func TestMetrics(t *testing.T) {
	t.Parallel()
	aviary := install(t, func(config *driver.Config) {
		config.MaxQueuedTurns = 1
		config.MaxQueueWait = time.Second
	})
	aviary.service.Room(1)
	one, other := aviary.supervisor(), aviary.supervisor()
	total := func(series string) float64 { return one.metric(series) + other.metric(series) }
	ended := func(s *supervisor, turn string) string {
		t.Helper()
		events := s.follow(turn)
		return events[len(events)-1].Type
	}

	completed := one.send(one.session(), "one")
	runner := aviary.given(completed.ID)
	if followed := total("aviary_turns_followed"); followed != 1 {
		t.Errorf("aviary_turns_followed = %v, want 1", followed)
	}
	thought := int64(3)
	runner.report(started("harness-session"))
	// A user answers one request; the other resolves with an outcome that
	// the Supervisor does not know.
	runner.report(asks("1", "rm -r build"))
	runner.report(asks("2", "git push"))
	if _, _, err := one.choose(completed.ID, "1", "never"); err != nil {
		t.Fatalf("the answer to the request: %v", err)
	}
	runner.answer()
	runner.report(answered("1", "selected", "never"))
	// A repeated resolution is counted once.
	runner.report(answered("1", "selected", "never"))
	runner.report(answered("2", "made up", ""))
	runner.report(finished("end_turn", &store.Usage{TotalTokens: 18, InputTokens: 11, OutputTokens: 7, ThoughtTokens: &thought}))
	if state := ended(one, completed.ID); state != "turn.completed" {
		t.Fatalf("first turn ended with %s, want turn.completed", state)
	}

	// A running turn, a queued turn that expires, and two refused messages.
	session := other.session()
	cancelled := other.send(session, "two")
	runner = aviary.given(cancelled.ID)
	runner.report(started("harness-session"))
	// A repeated start is counted once.
	runner.report(started("harness-session"))
	expired := one.send(one.session(), "three")
	if code, err := one.refused(session, "again"); code != "session_busy" {
		t.Fatalf("send to a busy session: %v with the code %q, want it refused as session_busy", err, code)
	}
	if code, err := other.refused(other.session(), "four"); code != "queue_full" {
		t.Fatalf("send to a full queue: %v with the code %q, want it refused as queue_full", err, code)
	}
	if state := ended(other, expired.ID); state != "turn.expired" {
		t.Fatalf("queued turn ended with %s, want turn.expired", state)
	}

	runner.report(asks("1", "rm -r build"))
	other.cancelling(cancelled.ID)
	runner.cancelled()
	runner.report(answered("1", "cancelled", ""))
	runner.report(finished("cancelled", nil))
	if state := ended(one, cancelled.ID); state != "turn.cancelled" {
		t.Fatalf("cancelled turn ended with %s, want turn.cancelled", state)
	}

	lost := other.send(other.session(), "five")
	runner = aviary.given(lost.ID)
	runner.report(started("harness-session"))
	runner.lose()
	if state := ended(other, lost.ID); state != "turn.failed" {
		t.Fatalf("turn without a sandbox ended with %s, want turn.failed", state)
	}

	expected := map[string]float64{
		// Three approval requests were resolved.
		`aviary_approval_wait_seconds_count{harness="opencode",outcome="reject_once"}`: 1,
		`aviary_approval_wait_seconds_count{harness="opencode",outcome="cancelled"}`:   1,
		`aviary_approval_wait_seconds_count{harness="opencode",outcome="other"}`:       1,
		"aviary_approval_wait_seconds_count":                                           3,
		// Four messages were accepted, each while no other turn was queued.
		"aviary_turn_queue_length_count":                       4,
		"aviary_turn_queue_length_sum":                         4,
		`aviary_messages_refused_total{reason="session_busy"}`: 1,
		`aviary_messages_refused_total{reason="queue_full"}`:   1,
		// Three turns were dispatched, started and ended.
		"aviary_turn_queue_duration_seconds_count":                                          3,
		"aviary_turn_startup_duration_seconds_count":                                        3,
		"aviary_turn_run_duration_seconds_count":                                            3,
		`aviary_turns_ended_total{harness="opencode",reason="",state="completed"}`:          1,
		`aviary_turns_ended_total{harness="opencode",reason="",state="cancelled"}`:          1,
		`aviary_turns_ended_total{harness="opencode",reason="",state="expired"}`:            1,
		`aviary_turns_ended_total{harness="opencode",reason="sandbox_lost",state="failed"}`: 1,
		"aviary_turns_ended_total":                                                          4,
		`aviary_turn_tokens_total{harness="opencode",kind="input"}`:                         11,
		`aviary_turn_tokens_total{harness="opencode",kind="output"}`:                        7,
		`aviary_turn_tokens_total{harness="opencode",kind="thought"}`:                       3,
		"aviary_turn_tokens_total":                                                          21,
		"aviary_turns_followed":                                                             0,
	}
	// A turn is counted shortly after its last event.
	differing := func() map[string]float64 {
		differing := map[string]float64{}
		for series, value := range expected {
			if reported := total(series); reported != value {
				differing[series] = reported
			}
		}
		return differing
	}
	for deadline := time.Now().Add(soon); len(differing()) > 0 && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	for series, reported := range differing() {
		t.Errorf("got %v for %s, want %v", reported, series, expected[series])
	}
}
