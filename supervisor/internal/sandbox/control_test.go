package sandbox

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

type controlExamples struct {
	Commands, SessionCommands []json.RawMessage
	Statuses                  []json.RawMessage
	Rejections                []struct {
		Status int
		Body   json.RawMessage
	}
	History []struct {
		Name, Data string
		Digest     Digest
	}
	Replay []struct {
		After  int64
		Reason Rejection
	}
	Retries []struct {
		Input  json.RawMessage
		Reason Rejection
	}
}

func examples(t *testing.T) controlExamples {
	t.Helper()
	raw, err := os.ReadFile("../../../test/turn-control/examples.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases controlExamples
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	return cases
}

func executions() (Execution, Execution) {
	first := Execution{
		Owner: Owner{
			SessionID:  uuid.MustParse("11111111-1111-4111-8111-111111111111"),
			TurnSeq:    7,
			TurnID:     uuid.MustParse("22222222-2222-4222-8222-222222222222"),
			ControlSeq: 9_007_199_254_740_993,
		},
		ExecutionID: uuid.MustParse("33333333-3333-4333-8333-333333333333"),
	}
	next := first
	next.Owner.ControlSeq++
	return first, next
}

func TestControlCommands(t *testing.T) {
	cases := examples(t)
	first, next := executions()
	input := Turn{Prompt: said("hello"), Instructions: "be brief", Environment: map[string]string{}, Surfaces: true}
	commands := []command{
		{Prepare: &preparation{first.Owner, input, false}},
		{Activate: &first},
		{Inspect: &first},
		{Adopt: &next},
		{Events: &replay{next, 12}},
		{AnswerApproval: &approvalAnswer{next, "2", "once"}},
		{AnswerSurface: &surfaceAnswer{next, "10", json.RawMessage(`{"text":"Send","action":{"name":"send"}}`)}},
		{Stop: &executionStop{next, 15_000}},
		{Confirm: &confirmation{next, 12}},
		{StopEarlier: &earlierTurns{next.Owner.SessionID, next.Owner.TurnSeq + 1, 15_000}},
	}
	writer := SessionWriter{first.Owner.SessionID, uuid.MustParse("44444444-4444-4444-8444-444444444444"), first.Owner.ControlSeq}
	sessionCommands := []command{
		{SessionEvents: &sessionReplay{writer, 8}},
		{ConfirmSession: &sessionCommit{writer, 12}},
		{AnswerSessionApproval: &sessionAnswer{writer, "11", "once"}},
		{StopWork: &workStop{writer, 9, 1798102805000000}},
	}
	if len(commands) != len(cases.Commands) || len(sessionCommands) != len(cases.SessionCommands) {
		t.Fatal("command examples are incomplete")
	}
	examples := slices.Concat(cases.Commands, cases.SessionCommands)
	for i, cmd := range slices.Concat(commands, sessionCommands) {
		got, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		var want bytes.Buffer
		if err := json.Compact(&want, examples[i]); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want.Bytes()) {
			t.Errorf("command %d = %s, want %s", i, got, &want)
		}
	}
	encoded, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	for _, retry := range cases.Retries {
		var reason Rejection
		if !bytes.Equal(encoded, retry.Input) {
			reason = InputConflict
		}
		if reason != retry.Reason {
			t.Errorf("retry %s, got %q, want %q", retry.Input, reason, retry.Reason)
		}
	}
}

func TestControlStatus(t *testing.T) {
	cases := examples(t)
	first, next := executions()
	// The digest of three events stands for that of any.
	some := cases.History[2].Digest
	want := []ExecutionStatus{
		{first, Prepared, 0, 0, Digest{}, Generation{}, 0, []string{}},
		{next, Active, 4, 21, some, Generation{Bytes: 672, Peak: Rate{21, 672}}, 4200 * time.Millisecond, []string{"2", "10"}},
		{next, Stopping, 4, 23, some, Generation{Bytes: 736, Peak: Rate{23, 736}}, 0, []string{}},
		{next, Finished, 4, 24, some, Generation{Bytes: 768, Peak: Rate{24, 768}}, 0, []string{}},
		{first, Aborted, 0, 0, Digest{}, Generation{}, 0, []string{}},
	}
	if len(want) != len(cases.Statuses) {
		t.Fatal("status examples are incomplete")
	}
	for i, status := range want {
		target := status.Execution
		if status.State == Prepared {
			target.ExecutionID = uuid.Nil
		}
		got, err := readStatus(cases.Statuses[i], target)
		if err != nil || !reflect.DeepEqual(got, status) {
			t.Errorf("readStatus %d = %+v, %v, want %+v", i, got, err, status)
		}
	}
	for _, status := range []ExecutionStatus{want[0], want[4]} {
		var refusal *ControlError
		if err := status.CheckReplay(0); !errors.As(err, &refusal) || refusal.Reason != NotActive {
			t.Errorf("replay %s: %v", status.State, err)
		}
	}
	for _, replay := range cases.Replay {
		err := want[1].CheckReplay(replay.After)
		var refused *ControlError
		if replay.Reason == "" && err == nil {
			continue
		}
		if !errors.As(err, &refused) || refused.Reason != replay.Reason {
			t.Errorf("after %d: %v, want %q", replay.After, err, replay.Reason)
		}
	}
}

func TestHistoryDigest(t *testing.T) {
	var digest Digest
	for i, e := range examples(t).History {
		digest = digest.Extend(Event{Seq: uint64(i + 1), Name: e.Name, Data: json.RawMessage(e.Data)})
		if digest != e.Digest {
			t.Fatalf("digest through event %d = %x, want %x", i+1, digest, e.Digest)
		}
	}
}

func TestControlRejectsInconsistentStatus(t *testing.T) {
	first, next := executions()
	cases := examples(t)
	body := cases.Statuses[1]
	for _, wrong := range []Execution{first, {Owner: next.Owner, ExecutionID: uuid.New()}} {
		if _, err := readStatus(body, wrong); err == nil {
			t.Errorf("accepted status of another execution or owner")
		}
	}
	for _, change := range [][2]string{
		{"state", `"future"`}, {"state", `"prepared"`}, {"state", `"finished"`},
		{"extra", "true"}, {"after", ""}, {"after", "null"}, {"after", "-1"},
		{"generation", ""}, {"generation", `{"bytes":-1}`}, {"generation", `{"bytes":0}`},
		{"through", "3"}, {"through", "9223372036854775808"},
		{"digest", ""}, {"digest", "null"}, {"digest", `"00"`}, {"digest", `"` + strings.Repeat("0", 64) + `"`}, {"digest", `"` + strings.Repeat("x", 64) + `"`},
		{"waiting", `["2","2"]`}, {"waiting", `["2","1"]`}, {"waiting", `["01"]`},
		{"waiting", `["22"]`}, {"waiting", `[""]`}, {"waiting", "null"},
		{"stalled_milliseconds", ""}, {"stalled_milliseconds", "-1"}, {"stalled_milliseconds", "9223372036855"},
	} {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(body, &fields); err != nil {
			t.Fatal(err)
		}
		if change[1] == "" {
			delete(fields, change[0])
		} else {
			fields[change[0]] = json.RawMessage(change[1])
		}
		invalid, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := readStatus(invalid, next); err == nil {
			t.Errorf("accepted %s = %s", change[0], change[1])
		}
	}
	// Only an active turn can stall.
	stopping := bytes.Replace(cases.Statuses[2], []byte(`"stalled_milliseconds": 0`), []byte(`"stalled_milliseconds": 1`), 1)
	if _, err := readStatus(stopping, next); err == nil || bytes.Equal(stopping, cases.Statuses[2]) {
		t.Error("accepted a stopping turn that stalls")
	}
	for _, key := range []string{"after", "After"} {
		extra := append([]byte(`{"`+key+`":4,`), body[1:]...)
		if _, err := readStatus(extra, next); err == nil {
			t.Errorf("accepted extra %s", key)
		}
	}
}

func TestControlRejections(t *testing.T) {
	cases := examples(t)
	reasons := []Rejection{
		InvalidRequest, ExecutionMissing, SessionMismatch, StaleTurn, TurnConflict, StaleControl,
		AdoptRequired, ExecutionMismatch, InputConflict, Busy, ExecutionAborted, NotActive,
		CancelUnsupported, ReplayGap, ReplayAhead,
	}
	if len(reasons) != len(cases.Rejections) {
		t.Fatal("rejection examples are incomplete")
	}
	for i, example := range cases.Rejections {
		err := readRejection(example.Status, example.Body)
		var refusal *ControlError
		if !errors.As(err, &refusal) || refusal.Reason != reasons[i] {
			t.Fatalf("rejection %d = %v, want %s", i, err, reasons[i])
		}
		if reasons[i] == Busy && (refusal.Current == nil || refusal.Current.Owner.TurnSeq != 6 || strings.Contains(err.Error(), refusal.Current.ExecutionID.String())) {
			t.Errorf("busy did not preserve the target privately")
		}
		if err := readRejection(500, example.Body); !errors.Is(err, errInvalidControl) {
			t.Errorf("accepted mismatched status for %s", reasons[i])
		}
	}
	for _, bad := range []struct {
		status int
		body   string
	}{
		{404, "404 page not found"}, {404, `{}`}, {409, `{"reason":"future"}`}, {409, `{"reason":"busy"}`},
		{409, `{"reason":"busy","current":{}}`}, {404, `{"reason":"execution_missing","message":"unexpected"}`},
		{404, `{"reason":"stale_turn","reason":"execution_missing"}`},
	} {
		if err := readRejection(bad.status, []byte(bad.body)); !errors.Is(err, errInvalidControl) {
			t.Errorf("accepted refusal %s", bad.body)
		}
	}
}
