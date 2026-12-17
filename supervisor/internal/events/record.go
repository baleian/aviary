package events

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/google/uuid"

	"aviary/supervisor/internal/turnrecord"
)

// Record returns the record of the turn's events so far, and the position of
// the last of them, after which Read returns the events that follow.
func (s *Streams) Record(ctx context.Context, turnID uuid.UUID) (*turnrecord.Record, string, error) {
	turn := turnrecord.New()
	after := Start
	for {
		batch, err := s.log.Read(ctx, turnID, after, 0)
		if err != nil {
			return nil, "", err
		}
		if len(batch) == 0 {
			return turn, after, nil
		}
		for _, event := range batch {
			if event.Type == TurnRewound {
				turn = turnrecord.New()
			}
			// Skip events that cannot be decoded, so that the rest of the
			// turn can still be read.
			if _, err := event.Apply(turn); err != nil {
				slog.WarnContext(ctx, "skip invalid turn event", "turn", turnID, "event", event.ID, "error", err)
			}
		}
		after = batch[len(batch)-1].ID
	}
}

// replied is the data of a SurfaceReplied event: the request, the reply that
// the call returns, the message that answered, as its sender sent it, and who
// sent it, if callers sign in.
type replied struct {
	Request string             `json:"request"`
	Reply   json.RawMessage    `json:"reply"`
	Message json.RawMessage    `json:"message,omitempty"`
	By      *turnrecord.Person `json:"by,omitempty"`
}

// answered is the data of an ApprovalAnswered event: the option, the message
// that chose it, as its sender sent it, and who sent it, if callers sign in.
type answered struct {
	ID       string             `json:"id"`
	OptionID string             `json:"option_id"`
	Message  json.RawMessage    `json:"message,omitempty"`
	By       *turnrecord.Person `json:"by,omitempty"`
}

// Apply folds the stream's answer notifications and runner events in log order.
func (e Event) Apply(record *turnrecord.Record) (turnrecord.Delta, error) {
	switch e.Type {
	case ApprovalAnswered:
		var a answered
		if err := json.Unmarshal([]byte(e.Data), &a); err != nil {
			return turnrecord.Delta{}, err
		}
		return turnrecord.Delta{}, record.Accept(a.ID, turnrecord.Answer{OptionID: a.OptionID, Message: a.Message, By: a.By})
	case SurfaceReplied:
		var a replied
		if err := json.Unmarshal([]byte(e.Data), &a); err != nil {
			return turnrecord.Delta{}, err
		}
		return turnrecord.Delta{}, record.Accept(a.Request, turnrecord.Answer{Reply: a.Reply, Message: a.Message, By: a.By})
	default:
		return record.Add(e.Type, e.Data)
	}
}
