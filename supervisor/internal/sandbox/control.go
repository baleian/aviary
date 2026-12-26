package sandbox

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
)

// Owner identifies a turn and the writer controlling it. ControlSeq is the
// revision at acquisition and stays fixed until the next handoff.
type Owner struct {
	SessionID  uuid.UUID `json:"session_id"`
	TurnSeq    int32     `json:"turn_seq"`
	TurnID     uuid.UUID `json:"turn_id"`
	ControlSeq int64     `json:"control_seq"`
}

func (o Owner) valid() bool {
	return o.SessionID != uuid.Nil && o.TurnID != uuid.Nil && o.TurnSeq > 0 && o.ControlSeq > 0
}

// Execution names a reservation. Its ID survives a handoff.
type Execution struct {
	Owner       Owner     `json:"owner"`
	ExecutionID uuid.UUID `json:"execution_id"`
}

func (e Execution) valid() bool {
	return e.Owner.valid() && e.ExecutionID != uuid.Nil
}

type command struct {
	SessionEvents         *sessionReplay  `json:"session_events,omitempty"`
	ConfirmSession        *sessionCommit  `json:"confirm_session,omitempty"`
	AnswerSessionApproval *sessionAnswer  `json:"answer_session_approval,omitempty"`
	StopWork              *workStop       `json:"stop_work,omitempty"`
	Prepare               *preparation    `json:"prepare,omitempty"`
	Activate              *Execution      `json:"activate,omitempty"`
	Inspect               *Execution      `json:"inspect,omitempty"`
	Adopt                 *Execution      `json:"adopt,omitempty"`
	Stop                  *executionStop  `json:"stop,omitempty"`
	Confirm               *confirmation   `json:"confirm,omitempty"`
	StopEarlier           *earlierTurns   `json:"stop_earlier,omitempty"`
	AnswerApproval        *approvalAnswer `json:"answer_approval,omitempty"`
	AnswerSurface         *surfaceAnswer  `json:"answer_surface,omitempty"`
	Events                *replay         `json:"events,omitempty"`
}

type preparation struct {
	Owner Owner `json:"owner"`
	Input Turn  `json:"input"`
	Fresh bool  `json:"fresh,omitempty"`
}

type executionStop struct {
	Execution Execution `json:"execution"`
	KillAfter int64     `json:"kill_after_milliseconds"`
}

type confirmation struct {
	Execution Execution `json:"execution"`
	Through   int64     `json:"through"`
}

type earlierTurns struct {
	SessionID uuid.UUID `json:"session_id"`
	TurnSeq   int32     `json:"turn_seq"`
	KillAfter int64     `json:"kill_after_milliseconds"`
}

type approvalAnswer struct {
	Execution Execution `json:"execution"`
	Request   string    `json:"request"`
	OptionID  string    `json:"option_id"`
}

type surfaceAnswer struct {
	Execution Execution       `json:"execution"`
	Request   string          `json:"request"`
	Reply     json.RawMessage `json:"reply"`
}

type replay struct {
	Execution Execution `json:"execution"`
	After     int64     `json:"after"`
}

type ExecutionState string

const (
	Prepared ExecutionState = "prepared"
	Active   ExecutionState = "active"
	Stopping ExecutionState = "stopping"
	Finished ExecutionState = "finished"
	Aborted  ExecutionState = "aborted"
)

// Generation counts serialized event names and JSON through the observed
// position. The two peaks can occur in different one-second intervals.
type Generation struct {
	Bytes      int64 `json:"bytes"`
	LastSecond Rate  `json:"last_second"`
	Peak       Rate  `json:"peak"`
}

type Rate struct {
	Events uint64 `json:"events"`
	Bytes  uint64 `json:"bytes"`
}

// ExecutionStatus describes a single observation. Events in (After, Through]
// are available for replay. Digest is that of the events through After.
// Stalled is how long an active execution has gone without progress, not
// counting the time that a person was asked or that the sandbox slept.
// Waiting lists open requests in issuance order.
type ExecutionStatus struct {
	Execution      Execution
	State          ExecutionState
	After, Through int64
	Digest         Digest
	Generation     Generation
	Stalled        time.Duration
	Waiting        []string
}

// Digest tells one history of a turn's events from another. Its zero value is
// that of no events.
type Digest [sha256.Size]byte

// Extend returns the digest of the history with the event, which is its next.
// It covers the JSON as the runner sent it, and events that are not shown.
func (d Digest) Extend(event Event) Digest {
	h := sha256.New()
	h.Write(d[:])
	var header [16]byte
	binary.BigEndian.PutUint64(header[:8], event.Seq)
	binary.BigEndian.PutUint64(header[8:], uint64(len(event.Name)))
	h.Write(header[:])
	h.Write([]byte(event.Name))
	h.Write(event.Data)
	h.Sum(d[:0])
	return d
}

func (d *Digest) UnmarshalText(text []byte) error {
	if len(text) != hex.EncodedLen(len(d)) {
		return errInvalidControl
	}
	_, err := hex.Decode(d[:], text)
	return err
}

var errInvalidControl = errors.New("invalid runner control response")

// Only prepare can receive a new execution ID. Never accept a reply for
// another writer, even if the runner reports the expected turn.
func readStatus(body []byte, want Execution) (ExecutionStatus, error) {
	var reply struct {
		Execution  Execution      `json:"execution"`
		State      ExecutionState `json:"state"`
		After      *int64         `json:"after"`
		Through    *int64         `json:"through"`
		Digest     *Digest        `json:"digest"`
		Generation *Generation    `json:"generation"`
		Stalled    *int64         `json:"stalled_milliseconds"`
		Waiting    []string       `json:"waiting"`
	}
	if err := jsonv2.Unmarshal(body, &reply, jsonv2.RejectUnknownMembers(true)); err != nil ||
		!reply.Execution.valid() || reply.Execution.Owner != want.Owner ||
		(want.ExecutionID != uuid.Nil && reply.Execution.ExecutionID != want.ExecutionID) ||
		reply.After == nil || reply.Through == nil || *reply.After < 0 || *reply.After > *reply.Through ||
		reply.Digest == nil || (*reply.Digest == Digest{}) != (*reply.After == 0) ||
		reply.Generation == nil || reply.Generation.Bytes < *reply.Through ||
		*reply.Through == 0 && reply.Generation.Bytes != 0 || reply.Waiting == nil ||
		reply.Stalled == nil || *reply.Stalled < 0 || *reply.Stalled > math.MaxInt64/int64(time.Millisecond) {
		return ExecutionStatus{}, errInvalidControl
	}
	s := ExecutionStatus{
		reply.Execution, reply.State, *reply.After, *reply.Through, *reply.Digest, *reply.Generation,
		time.Duration(*reply.Stalled) * time.Millisecond, reply.Waiting,
	}
	switch s.State {
	case Prepared, Aborted:
		if s.Through != 0 {
			return ExecutionStatus{}, errInvalidControl
		}
	case Finished:
		if s.Through == 0 {
			return ExecutionStatus{}, errInvalidControl
		}
	case Active, Stopping:
	default:
		return ExecutionStatus{}, errInvalidControl
	}
	if (len(s.Waiting) != 0 || s.Stalled != 0) && s.State != Active {
		return ExecutionStatus{}, errInvalidControl
	}
	var previous int64
	for _, id := range s.Waiting {
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil || n <= previous || n > s.Through || strconv.FormatInt(n, 10) != id {
			return ExecutionStatus{}, errInvalidControl
		}
		previous = n
	}
	return s, nil
}

// Rejection is a machine-readable reason for refusing a control command.
type Rejection string

const (
	InvalidRequest    Rejection = "invalid_request"
	ExecutionMissing  Rejection = "execution_missing"
	SessionMismatch   Rejection = "session_mismatch"
	StaleTurn         Rejection = "stale_turn"
	TurnConflict      Rejection = "turn_conflict"
	StaleControl      Rejection = "stale_control"
	AdoptRequired     Rejection = "adopt_required"
	ExecutionMismatch Rejection = "execution_mismatch"
	InputConflict     Rejection = "input_conflict"
	Busy              Rejection = "busy"
	ExecutionAborted  Rejection = "aborted"
	NotActive         Rejection = "not_active"
	CancelUnsupported Rejection = "cancel_unsupported"
	ReplayGap         Rejection = "replay_gap"
	ReplayAhead       Rejection = "replay_ahead"
)

func (s ExecutionStatus) CheckReplay(after int64) error {
	switch {
	case after < 0:
		return &ControlError{Reason: InvalidRequest}
	case s.State == Prepared || s.State == Aborted:
		return &ControlError{Reason: NotActive}
	case after < s.After:
		return &ControlError{Reason: ReplayGap}
	case after > s.Through:
		return &ControlError{Reason: ReplayAhead}
	}
	return nil
}

// ControlError carries a verified refusal. The current execution on busy
// must be checked against the session's records before any cleanup.
type ControlError struct {
	Reason  Rejection  `json:"reason"`
	Current *Execution `json:"current,omitempty"`
}

func (e *ControlError) Error() string {
	return "runner refused command: " + string(e.Reason)
}

// A router's 404 or a malformed reply says nothing about an execution.
func readRejection(status int, body []byte) error {
	var e ControlError
	if err := jsonv2.Unmarshal(body, &e, jsonv2.RejectUnknownMembers(true)); err != nil {
		return errInvalidControl
	}
	want := http.StatusConflict
	switch e.Reason {
	case InvalidRequest:
		want = http.StatusBadRequest
	case ExecutionMissing:
		want = http.StatusNotFound
	case Busy:
		if e.Current == nil || !e.Current.valid() {
			return errInvalidControl
		}
	case SessionMismatch, StaleTurn, TurnConflict, StaleControl, AdoptRequired,
		ExecutionMismatch, InputConflict, ExecutionAborted, NotActive, CancelUnsupported, ReplayGap, ReplayAhead:
	default:
		return errInvalidControl
	}
	if status != want || (e.Reason != Busy && e.Current != nil) {
		return errInvalidControl
	}
	return &e
}
