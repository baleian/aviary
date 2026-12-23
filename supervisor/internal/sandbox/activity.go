package sandbox

import (
	"context"
	"strconv"
	"time"

	"github.com/google/uuid"
)

// SessionWriter fences a receiver independently of the current prompt.
type SessionWriter struct {
	SessionID  uuid.UUID `json:"session_id"`
	StreamID   uuid.UUID `json:"stream_id"`
	ControlSeq int64     `json:"control_seq"`
}

type sessionReplay struct {
	Writer SessionWriter `json:"writer"`
	After  int64         `json:"after"`
}

type sessionCommit struct {
	Writer  SessionWriter `json:"writer"`
	Through int64         `json:"through"`
}

type sessionAnswer struct {
	Writer   SessionWriter `json:"writer"`
	Request  string        `json:"request"`
	OptionID string        `json:"option_id"`
}

type workStop struct {
	Writer  SessionWriter `json:"writer"`
	Work    int64         `json:"work"`
	Attempt int64         `json:"attempt"`
}

func (r *Runner) SessionEvents(ctx context.Context, writer SessionWriter, after int64, opened func(), each func(Event) error) error {
	return r.stream(ctx, command{SessionEvents: &sessionReplay{writer, after}}, after, opened, each)
}

func (r *Runner) ConfirmSession(ctx context.Context, writer SessionWriter, through int64) error {
	return r.acknowledge(ctx, command{ConfirmSession: &sessionCommit{writer, through}})
}

// StopWork asks the harness to stop the work. The command can be repeated
// until the request's deadline, by which the Runner tells it from a later
// request.
func (r *Runner) StopWork(ctx context.Context, writer SessionWriter, work int64, deadline time.Time) error {
	return r.acknowledge(ctx, command{StopWork: &workStop{writer, work, deadline.UnixMicro()}})
}

func (r *Runner) AnswerSessionApproval(ctx context.Context, writer SessionWriter, seq int64, option string) error {
	return r.acknowledge(ctx, command{AnswerSessionApproval: &sessionAnswer{writer, strconv.FormatInt(seq, 10), option}})
}
