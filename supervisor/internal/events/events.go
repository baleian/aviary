// Package events keeps the events of running turns in a log that all
// Supervisors share, so that any Supervisor can run a turn and stream it to a
// client. The log forgets a turn a while after the store has the turn's
// record. The Supervisors also send each other announcements through the
// log.
package events

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
)

// Events that the Supervisor writes. All other events come from the runner.
const (
	// SessionTurn tells a session's stream that a turn of the session was
	// queued, and who sent it.
	SessionTurn = "session.turn"
	// SessionContext tells a session's stream how full the context of the
	// session's harness is.
	SessionContext = "session.context"
	// SessionSandbox tells a session's stream how the session's sandbox is
	// readied for a turn.
	SessionSandbox = "session.sandbox"
	// SessionResources tells a session's stream how much of the CPU and
	// memory of the session's sandbox is in use.
	SessionResources = "session.resources"
	// TurnStarted reports that the turn's harness is ready for the message.
	TurnStarted = "turn.started"
	// TurnRewound reports that the turn's events follow again from the
	// first, because the log lost some of them.
	TurnRewound = "turn.rewound"
	// ApprovalAnswered holds a person's answer to an approval request of
	// the turn's harness, until the harness has it. It is not told to
	// clients.
	ApprovalAnswered = "approval.answered"
	// SurfaceReplied holds a person's answer on the surface on which a call
	// of the turn's harness waits, until the harness has it. It is not told
	// to clients.
	SurfaceReplied = "surface.replied"
	// TurnCompleted, TurnFailed, TurnCancelled and TurnExpired report how
	// the turn ended. One of them is the last event of every turn.
	TurnCompleted = "turn.completed"
	TurnFailed    = "turn.failed"
	TurnCancelled = "turn.cancelled"
	TurnExpired   = "turn.expired"
)

// cancelChannel announces cancel requests.
const cancelChannel = "turns:cancel"

// answerChannel announces answers to approval requests.
const answerChannel = "turns:answer"

// Kept is the default time for which a turn's events are kept after the
// store has the turn's record.
const Kept = time.Hour

// Streams are the event streams of the turns in a Log.
type Streams struct {
	log  Log
	kept time.Duration
}

// New returns the streams of the turns in log, which keeps the events of a
// turn for kept after the store has the turn's record.
func New(log Log, kept time.Duration) *Streams {
	return &Streams{log: log, kept: kept}
}

func (s *Streams) Close() {
	s.log.Close()
}

// Append appends an event to the turn's stream, with data encoded as JSON.
func (s *Streams) Append(ctx context.Context, turnID uuid.UUID, eventType string, data any) error {
	encoded, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return s.log.Append(ctx, turnID, eventType, string(encoded))
}

// Person is a person or a service that did what an event tells, where
// callers sign in: the issuer of its token, its subject there, and its name
// if it has one.
type Person struct {
	Issuer  string `json:"issuer"`
	Subject string `json:"subject"`
	Name    string `json:"name,omitempty"`
}

// PersonOf returns the person with the name, or nil for no one.
func PersonOf(person store.Person, name string) *Person {
	if person.IsZero() {
		return nil
	}
	return &Person{Issuer: person.Issuer, Subject: person.Subject, Name: name}
}

// SessionTold is the data of a SessionTurn event: the turn and its number in
// the session, and who sent it where callers sign in.
type SessionTold struct {
	Turn       uuid.UUID     `json:"turn"`
	Seq        int           `json:"seq"`
	Sender     *store.Person `json:"sender,omitempty"`
	SenderName string        `json:"sender_name,omitempty"`
}

// ContextTold is the data of a SessionContext event: how full the context
// of the session's harness is, Used tokens of a window of Size, or 0 if the
// size is not known.
type ContextTold struct {
	Used uint64 `json:"used"`
	Size uint64 `json:"size,omitempty"`
}

// How a session's sandbox is readied for a turn, as SessionSandbox events
// tell it: a new sandbox starts, or the sandbox wakes from its snapshot, until
// the turn's harness is ready for the message, or the turn ends before.
const (
	SandboxStarting = "starting"
	SandboxWaking   = "waking"
	SandboxReady    = "ready"
	SandboxEnded    = "ended"
)

// SandboxTold is the data of a SessionSandbox event: how the session's
// sandbox is readied for the turn.
type SandboxTold struct {
	Turn  uuid.UUID `json:"turn"`
	State string    `json:"state"`
}

// ResourcesTold is the data of a SessionResources event: how much of the CPU
// and memory of the session's sandbox is in use, of what the sandbox has:
// CPUs, of which 0.5 is half of one, and bytes of memory.
type ResourcesTold struct {
	CPU struct {
		Used  float64 `json:"used"`
		Limit float64 `json:"limit"`
	} `json:"cpu"`
	Memory struct {
		Used  uint64 `json:"used"`
		Limit uint64 `json:"limit"`
	} `json:"memory"`
}

// TellSession tells the session's stream that the turn was queued.
func (s *Streams) TellSession(ctx context.Context, sessionID uuid.UUID, told SessionTold) error {
	return s.tell(ctx, sessionID, SessionTurn, told)
}

// TellContext tells the session's stream how full the context of the
// session's harness is.
func (s *Streams) TellContext(ctx context.Context, sessionID uuid.UUID, told ContextTold) error {
	return s.tell(ctx, sessionID, SessionContext, told)
}

// TellSandbox tells the session's stream how its sandbox is readied for a
// turn.
func (s *Streams) TellSandbox(ctx context.Context, sessionID uuid.UUID, told SandboxTold) error {
	return s.tell(ctx, sessionID, SessionSandbox, told)
}

// TellResources tells the session's stream how much of the CPU and memory of
// the session's sandbox is in use.
func (s *Streams) TellResources(ctx context.Context, sessionID uuid.UUID, told ResourcesTold) error {
	return s.tell(ctx, sessionID, SessionResources, told)
}

// tell appends an event to the session's stream. The log keeps the stream
// for as long after its last event as it keeps a turn's events after the
// turn's record is in the store.
func (s *Streams) tell(ctx context.Context, sessionID uuid.UUID, eventType string, data any) error {
	if err := s.Append(ctx, sessionID, eventType, data); err != nil {
		return err
	}
	return s.log.Expire(ctx, sessionID, s.kept)
}

// ReadSession returns the events of the session's stream after the position
// after, which is Start or an event ID, oldest first, waiting up to wait for
// one if none follow.
func (s *Streams) ReadSession(ctx context.Context, sessionID uuid.UUID, after string, wait time.Duration) ([]Event, error) {
	return s.log.Read(ctx, sessionID, after, wait)
}

// Receive records message seq of the turn's runner and, if eventType is not
// empty, appends its event to the turn's stream. A message that is already
// recorded is ignored, and one that does not follow the last recorded one
// returns ErrGap.
func (s *Streams) Receive(ctx context.Context, turnID uuid.UUID, seq uint64, eventType string, data any) error {
	var encoded []byte
	if eventType != "" {
		var err error
		if encoded, err = json.Marshal(data); err != nil {
			return err
		}
	}
	return s.log.Receive(ctx, turnID, seq, eventType, string(encoded))
}

// Received returns the sequence number of the last recorded message of the
// turn's runner, or 0 if there is none.
func (s *Streams) Received(ctx context.Context, turnID uuid.UUID) (uint64, error) {
	return s.log.Received(ctx, turnID)
}

// Rewind deletes the turn's data from the log and appends TurnRewound, so
// that the runner's messages are recorded again from the first.
func (s *Streams) Rewind(ctx context.Context, turnID uuid.UUID) error {
	if err := s.log.Expire(ctx, turnID, 0); err != nil {
		return err
	}
	return s.Append(ctx, turnID, TurnRewound, struct{}{})
}

// Forget deletes the turn's data from the log at once.
func (s *Streams) Forget(ctx context.Context, turnID uuid.UUID) error {
	return s.log.Expire(ctx, turnID, 0)
}

// Follow acquires or renews follower's lease on the turn, and reports whether
// follower holds it. The follower drives the turn and records its outcome,
// and renews the lease before it expires; otherwise it is taken to be gone,
// and the next Supervisor that asks takes the turn over.
//
// The lease avoids duplicate work but does not guarantee exclusivity: a log
// that loses its data can give a followed turn to another Supervisor. What
// the Supervisors record about a turn takes effect once, however many of
// them record it.
func (s *Streams) Follow(ctx context.Context, turnID, follower uuid.UUID, lease time.Duration) (bool, error) {
	return s.log.Follow(ctx, turnID, follower, lease)
}

// Renew extends follower's lease and reports whether it still held the turn.
func (s *Streams) Renew(ctx context.Context, turnID, follower uuid.UUID, lease time.Duration) (bool, error) {
	return s.log.Renew(ctx, turnID, follower, lease)
}

// Leave releases follower's lease on the turn when it is done with the turn
// or stops, so that the next Supervisor that asks can follow it at once.
func (s *Streams) Leave(ctx context.Context, turnID, follower uuid.UUID) error {
	return s.log.Leave(ctx, turnID, follower)
}

// KeepToken keeps the token of a person or a service, sealed, until the
// token expires, in place of the one kept before: the token of its latest
// message, which the egress gateway puts into the requests of the turns that
// it sends to the endpoints that take it.
func (s *Streams) KeepToken(ctx context.Context, person store.Person, sealed []byte, until time.Time) error {
	return s.log.Keep(ctx, tokenName(person), base64.StdEncoding.EncodeToString(sealed), until)
}

// Token returns the sealed token that is kept for a person or a service, and
// false if none is, as when it expired.
func (s *Streams) Token(ctx context.Context, person store.Person) ([]byte, bool, error) {
	kept, found, err := s.log.Kept(ctx, tokenName(person))
	if err != nil || !found {
		return nil, false, err
	}
	sealed, err := base64.StdEncoding.DecodeString(kept)
	return sealed, err == nil, err
}

// tokenName names the token of the person by a hash of its issuer and
// subject, which may hold any characters.
func tokenName(person store.Person) string {
	sum := sha256.Sum256([]byte(person.Issuer + "\x00" + person.Subject))
	return "token:" + hex.EncodeToString(sum[:])
}

// AnnounceCancel tells every Supervisor that the turn was asked to stop,
// since any of them may follow the turn.
func (s *Streams) AnnounceCancel(ctx context.Context, turnID uuid.UUID) error {
	return s.log.Announce(ctx, cancelChannel, turnID)
}

// WatchCancels calls cancel for every turn announced by AnnounceCancel, until
// ctx is done. It misses announcements while the log is unreachable.
func (s *Streams) WatchCancels(ctx context.Context, cancel func(turnID uuid.UUID)) {
	s.log.Watch(ctx, cancelChannel, cancel)
}

// Answer keeps a person's answer to the approval request of the turn's
// harness that the runner numbered request: the option, the message that
// chose it, as its sender sent it, and who sent it, if callers sign in. It
// tells every Supervisor of it, since any of them may follow the turn. The
// first answer to a request stands.
func (s *Streams) Answer(ctx context.Context, turnID uuid.UUID, request, optionID string, message json.RawMessage, by *Person) error {
	answer := answered{ID: request, OptionID: optionID, Message: message, By: by}
	if err := s.Append(ctx, turnID, ApprovalAnswered, answer); err != nil {
		return err
	}
	return s.log.Announce(ctx, answerChannel, turnID)
}

// Reply keeps a person's answer on the surface on which a call of the turn's
// harness waits, which the runner numbered request: the reply that the call
// returns, the message that answered, as its sender sent it, and who sent
// it, if callers sign in. It tells every Supervisor of it, as Answer does.
// The first answer to a request stands.
func (s *Streams) Reply(ctx context.Context, turnID uuid.UUID, request string, reply, message json.RawMessage, by *Person) error {
	replied := replied{Request: request, Reply: reply, Message: message, By: by}
	if err := s.Append(ctx, turnID, SurfaceReplied, replied); err != nil {
		return err
	}
	return s.log.Announce(ctx, answerChannel, turnID)
}

// WatchAnswers calls answered for every turn announced by Answer or Reply,
// until ctx is done. Like WatchCancels, it misses announcements while the log is
// unreachable.
func (s *Streams) WatchAnswers(ctx context.Context, answered func(turnID uuid.UUID)) {
	s.log.Watch(ctx, answerChannel, answered)
}

// Last returns the last event of an ended turn. canceller is the name of who
// cancelled a cancelled turn, if it has one.
func Last(turn store.Turn, canceller string) (eventType string, data any) {
	switch turn.State {
	case store.TurnCompleted:
		return TurnCompleted, struct {
			StopReason *string      `json:"stop_reason"`
			Usage      *store.Usage `json:"usage,omitempty"`
		}{turn.StopReason, turn.Usage}
	case store.TurnCancelled:
		return TurnCancelled, struct {
			By *Person `json:"by,omitempty"`
		}{PersonOf(turn.CancelledBy, canceller)}
	case store.TurnExpired:
		return TurnExpired, struct{}{}
	}
	var failure store.Failure
	if turn.Failure != nil {
		failure = *turn.Failure
	}
	return TurnFailed, struct {
		Reason  string          `json:"reason,omitempty"`
		Message string          `json:"message,omitempty"`
		Data    json.RawMessage `json:"data,omitempty"`
	}{failure.Reason, failure.Message, failure.Data}
}

// IsLast reports whether an event of this type is the last of its turn.
func IsLast(eventType string) bool {
	switch eventType {
	case TurnCompleted, TurnFailed, TurnCancelled, TurnExpired:
		return true
	}
	return false
}

// AppendLast appends the turn's last event, as Last returns it. The log
// keeps the turn's data until Retire.
func (s *Streams) AppendLast(ctx context.Context, turn store.Turn, canceller string) error {
	eventType, data := Last(turn, canceller)
	return s.Append(ctx, turn.ID, eventType, data)
}

// Retire schedules the deletion of the ended turn's data from the log, once
// the store has the turn's record. Until then, clients that follow the turn
// read its events from the log.
func (s *Streams) Retire(ctx context.Context, turnID uuid.UUID) error {
	return s.log.Expire(ctx, turnID, s.kept)
}

// Read returns the turn's events after the position after, oldest first. If
// there are none, it waits up to wait for one, and returns none if nothing
// arrives.
func (s *Streams) Read(ctx context.Context, turnID uuid.UUID, after string, wait time.Duration) ([]Event, error) {
	return s.log.Read(ctx, turnID, after, wait)
}
