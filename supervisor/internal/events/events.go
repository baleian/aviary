// Package events shares live turn and session streams, leases and
// announcements between Supervisors.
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
	"aviary/supervisor/internal/turnrecord"
)

// Events that the Supervisor writes. All other events come from the runner.
const (
	// SessionTurn tells a session's stream that a turn of the session was
	// queued, and who sent it.
	SessionTurn = "session.turn"
	// SessionContext tells a session's stream how full the context of the
	// session's harness is.
	SessionContext = "session.context"
	// SessionTitle tells a session's stream the title that the session's
	// harness gives the conversation.
	SessionTitle = "session.title"
	// SessionSandbox tells a session's stream how the session's sandbox is
	// readied for a turn.
	SessionSandbox = "session.sandbox"
	// SessionResources tells a session's stream how much of the CPU and
	// memory of the session's sandbox is in use.
	SessionResources = "session.resources"
	// TurnStarted reports that the turn's harness is ready for the message.
	TurnStarted = "turn.started"
	// TurnCompleted, TurnFailed, TurnCancelled and TurnExpired report how
	// the turn ended.
	TurnCompleted = "turn.completed"
	TurnFailed    = "turn.failed"
	TurnCancelled = "turn.cancelled"
	TurnExpired   = "turn.expired"
)

// cancelChannel announces cancel requests.
const cancelChannel = "turns:cancel"

// answerChannel announces answers to waiting requests.
const answerChannel = "turns:answer"

// outputChannel announces the sessions whose background work goes on.
const outputChannel = "sessions:output"

// Kept is the default retention of an event stream.
const Kept = time.Hour

// Streams are the event streams of the turns in a Log.
type Streams struct {
	log  Log
	kept time.Duration
}

// New keeps session streams and published outputs for kept after the
// last new entry.
func New(log Log, kept time.Duration) *Streams {
	return &Streams{log: log, kept: kept}
}

func (s *Streams) Close() {
	s.log.Close()
}

func (s *Streams) CheckWrites(ctx context.Context) error {
	return s.log.CheckWrites(ctx)
}

// PersonOf returns the person with the name, or nil for no one.
func PersonOf(person store.Person, name string) *turnrecord.Person {
	if person.IsZero() {
		return nil
	}
	return &turnrecord.Person{Issuer: person.Issuer, Subject: person.Subject, Name: name}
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

// TitleTold is the data of a SessionTitle event: the title that the
// session's harness gives the conversation.
type TitleTold struct {
	Title string `json:"title"`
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
	return s.tell(ctx, sessionID, SessionTurn, false, told)
}

// The following tell how something is now. The stream keeps only the newest
// of each, however often it is told.

// TellContext tells the session's stream how full the context of the
// session's harness is.
func (s *Streams) TellContext(ctx context.Context, sessionID uuid.UUID, told ContextTold) error {
	return s.tell(ctx, sessionID, SessionContext, true, told)
}

// TellTitle tells the session's stream the title that the session's harness
// gives the conversation.
func (s *Streams) TellTitle(ctx context.Context, sessionID uuid.UUID, told TitleTold) error {
	return s.tell(ctx, sessionID, SessionTitle, true, told)
}

// TellSandbox tells the session's stream how its sandbox is readied for a
// turn.
func (s *Streams) TellSandbox(ctx context.Context, sessionID uuid.UUID, told SandboxTold) error {
	return s.tell(ctx, sessionID, SessionSandbox, true, told)
}

// TellResources tells the session's stream how much of the CPU and memory of
// the session's sandbox is in use.
func (s *Streams) TellResources(ctx context.Context, sessionID uuid.UUID, told ResourcesTold) error {
	return s.tell(ctx, sessionID, SessionResources, true, told)
}

func (s *Streams) tell(ctx context.Context, sessionID uuid.UUID, eventType string, replaces bool, data any) error {
	encoded, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return s.log.AppendSession(ctx, sessionID, eventType, string(encoded), replaces, s.kept)
}

// ReadSession returns the events of the session's stream after the position
// after, which is Start or an event ID, oldest first, waiting up to wait for
// one if none follow.
func (s *Streams) ReadSession(ctx context.Context, sessionID uuid.UUID, after string, wait time.Duration) ([]Event, error) {
	return s.log.Read(ctx, sessionID, after, wait)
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

// AnnounceAnswer wakes the follower after the answer commits.
func (s *Streams) AnnounceAnswer(ctx context.Context, turnID uuid.UUID) error {
	return s.log.Announce(ctx, answerChannel, turnID)
}

// WatchAnswers calls answered for every turn announced by AnnounceAnswer,
// until ctx is done. Like WatchCancels, it misses announcements while the log is
// unreachable.
func (s *Streams) WatchAnswers(ctx context.Context, answered func(turnID uuid.UUID)) {
	s.log.Watch(ctx, answerChannel, answered)
}

// AnnounceOutput tells every Supervisor that more events of the session's
// work are saved, for the clients that show them.
func (s *Streams) AnnounceOutput(ctx context.Context, sessionID uuid.UUID) error {
	return s.log.Announce(ctx, outputChannel, sessionID)
}

// WatchOutputs calls saved for every session announced by AnnounceOutput,
// until ctx is done. Like WatchCancels, it misses announcements while the log
// is unreachable.
func (s *Streams) WatchOutputs(ctx context.Context, saved func(sessionID uuid.UUID)) {
	s.log.Watch(ctx, outputChannel, saved)
}

// Final contains the fields of the terminal notice. The API adds the
// public execution classification when projecting a saved turn.
type Final struct {
	StopReason *string            `json:"stop_reason,omitempty"`
	Usage      *store.Usage       `json:"usage,omitempty"`
	By         *turnrecord.Person `json:"by,omitempty"`
	Reason     string             `json:"reason,omitempty"`
	Message    string             `json:"message,omitempty"`
	Data       json.RawMessage    `json:"data,omitempty"`
	Failure    *store.Failure     `json:"failure,omitempty"`
	Execution  string             `json:"execution,omitempty"`
	Incomplete bool               `json:"incomplete,omitempty"`
}

// Last returns the last event of an ended turn.
func Last(turn store.Turn, canceller string) (string, Final) {
	data := Final{Incomplete: turn.RecordIncomplete}
	switch turn.State {
	case store.TurnCompleted:
		data.StopReason, data.Usage = turn.StopReason, turn.Usage
		return TurnCompleted, data
	case store.TurnCancelled:
		data.By, data.Failure = PersonOf(turn.CancelledBy, canceller), turn.Failure
		return TurnCancelled, data
	case store.TurnExpired:
		return TurnExpired, data
	}
	if f := turn.Failure; f != nil {
		data.Reason, data.Message, data.Data = f.Reason, f.Message, f.Data
	}
	return TurnFailed, data
}

// IsLast reports whether an event of this type is the last of its turn.
func IsLast(eventType string) bool {
	switch eventType {
	case TurnCompleted, TurnFailed, TurnCancelled, TurnExpired:
		return true
	}
	return false
}

// Read returns the turn's events after the position after, oldest first. If
// there are none, it waits up to wait for one, and returns none if nothing
// arrives.
func (s *Streams) Read(ctx context.Context, turnID uuid.UUID, after string, wait time.Duration) ([]Event, error) {
	return s.log.Read(ctx, turnID, after, wait)
}
