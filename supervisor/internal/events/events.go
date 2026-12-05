// Package events keeps what is said in running turns in a log that all
// Supervisors share: the message of each turn and the events of its agent,
// so that any Supervisor can run the turn and stream it to a client. The log
// forgets a turn a while after it ends. The Supervisors also send each other
// announcements through the log.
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
	// TurnMessage holds the text of the turn's message. It is the first
	// event of a turn, and is not told to clients.
	TurnMessage = "turn.message"
	// TurnStarted reports that the turn's harness is ready for the message.
	TurnStarted = "turn.started"
	// TurnRewound reports that the turn's events follow again from the
	// first, because the log lost some of them.
	TurnRewound = "turn.rewound"
	// ApprovalAnswered holds a person's answer to an approval request of
	// the turn's harness, until the harness has it. It is not told to
	// clients.
	ApprovalAnswered = "approval.answered"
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

// Kept is the default time for which a turn's events are kept after it ends.
const Kept = time.Hour

// Streams are the event streams of the turns in a Log.
type Streams struct {
	log  Log
	kept time.Duration
}

// New returns the streams of the turns in log, which keeps the events of a
// turn for kept after the turn ends.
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

// said is the data of a TurnMessage event.
type said struct {
	Text string `json:"text"`
}

// KeepMessage keeps the text of the turn's message, as the turn's first
// event.
func (s *Streams) KeepMessage(ctx context.Context, turnID uuid.UUID, text string) error {
	return s.Append(ctx, turnID, TurnMessage, said{text})
}

// Message returns the text of the turn's message, and whether the log has
// it.
func (s *Streams) Message(ctx context.Context, turnID uuid.UUID) (string, bool, error) {
	first, err := s.log.Read(ctx, turnID, Start, 0)
	if err != nil {
		return "", false, err
	}
	for _, event := range first {
		if event.Type != TurnMessage {
			continue
		}
		var message said
		if err := json.Unmarshal([]byte(event.Data), &message); err != nil {
			return "", false, err
		}
		return message.Text, true, nil
	}
	return "", false, nil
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
// harness that the runner numbered request, and tells every Supervisor of
// it, since any of them may follow the turn. The first answer to a request
// stands.
func (s *Streams) Answer(ctx context.Context, turnID uuid.UUID, request, optionID string) error {
	answer := answered{ID: request, OptionID: optionID}
	if err := s.Append(ctx, turnID, ApprovalAnswered, answer); err != nil {
		return err
	}
	return s.log.Announce(ctx, answerChannel, turnID)
}

// WatchAnswers calls answered for every turn announced by Answer, until ctx
// is done. Like WatchCancels, it misses announcements while the log is
// unreachable.
func (s *Streams) WatchAnswers(ctx context.Context, answered func(turnID uuid.UUID)) {
	s.log.Watch(ctx, answerChannel, answered)
}

// Last returns the last event of an ended turn.
func Last(turn store.Turn) (eventType string, data any) {
	switch turn.State {
	case store.TurnCompleted:
		return TurnCompleted, struct {
			StopReason *string      `json:"stop_reason"`
			Usage      *store.Usage `json:"usage,omitempty"`
		}{turn.StopReason, turn.Usage}
	case store.TurnCancelled:
		return TurnCancelled, struct{}{}
	case store.TurnExpired:
		return TurnExpired, struct{}{}
	}
	var failure store.Failure
	if turn.Failure != nil {
		failure = *turn.Failure
	}
	return TurnFailed, struct {
		Reason  string `json:"reason,omitempty"`
		Message string `json:"message,omitempty"`
	}{failure.Reason, failure.Message}
}

// IsLast reports whether an event of this type is the last of its turn.
func IsLast(eventType string) bool {
	switch eventType {
	case TurnCompleted, TurnFailed, TurnCancelled, TurnExpired:
		return true
	}
	return false
}

// AppendLast appends the turn's last event and schedules the deletion of the
// turn's data from the log.
func (s *Streams) AppendLast(ctx context.Context, turn store.Turn) error {
	eventType, data := Last(turn)
	if err := s.Append(ctx, turn.ID, eventType, data); err != nil {
		return err
	}
	return s.log.Expire(ctx, turn.ID, s.kept)
}

// Read returns the turn's events after the position after, oldest first. If
// there are none, it waits up to wait for one, and returns none if nothing
// arrives.
func (s *Streams) Read(ctx context.Context, turnID uuid.UUID, after string, wait time.Duration) ([]Event, error) {
	return s.log.Read(ctx, turnID, after, wait)
}
