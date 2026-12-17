package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
)

// Prepare reserves the input without running it. Retries must encode the
// same input, including the contents of any raw JSON fields.
func (r *Runner) Prepare(ctx context.Context, owner Owner, input Turn) (ExecutionStatus, error) {
	if input.Environment == nil {
		input.Environment = map[string]string{}
	}
	return r.command(ctx, Execution{Owner: owner}, command{Prepare: &preparation{owner, input}})
}

// Activate consumes a specific reservation. A lost reply leaves its
// execution uncertain. This client never retries an activation.
func (r *Runner) Activate(ctx context.Context, e Execution) (ExecutionStatus, error) {
	return r.command(ctx, e, command{Activate: &e})
}

func (r *Runner) Inspect(ctx context.Context, e Execution) (ExecutionStatus, error) {
	return r.command(ctx, e, command{Inspect: &e})
}

// Adopt takes over the same execution with the new writer's control sequence.
func (r *Runner) Adopt(ctx context.Context, e Execution) (ExecutionStatus, error) {
	return r.command(ctx, e, command{Adopt: &e})
}

// Stop revokes a reservation or asks its execution to stop. Stopping
// still requires following the execution to its terminal event.
func (r *Runner) Stop(ctx context.Context, e Execution) (ExecutionStatus, error) {
	return r.command(ctx, e, command{Stop: &e})
}

// Answers are confirmed by their resolution events, even after a successful send.
func (r *Runner) AnswerApproval(ctx context.Context, e Execution, request, option string) error {
	if !requestID(request) || option == "" {
		return &ControlError{Reason: InvalidRequest}
	}
	_, err := r.command(ctx, e, command{AnswerApproval: &approvalAnswer{e, request, option}})
	return err
}

func (r *Runner) ReplySurface(ctx context.Context, e Execution, request string, reply json.RawMessage) error {
	if !requestID(request) || !json.Valid(reply) {
		return &ControlError{Reason: InvalidRequest}
	}
	_, err := r.command(ctx, e, command{AnswerSurface: &surfaceAnswer{e, request, reply}})
	return err
}

func requestID(s string) bool {
	n, err := strconv.ParseInt(s, 10, 64)
	return err == nil && n > 0 && strconv.FormatInt(n, 10) == s
}

func (r *Runner) command(ctx context.Context, want Execution, cmd command) (ExecutionStatus, error) {
	if !want.Owner.valid() || (cmd.Prepare == nil && !want.valid()) {
		return ExecutionStatus{}, &ControlError{Reason: InvalidRequest}
	}
	ctx, cancel := context.WithTimeout(ctx, told)
	defer cancel()
	answer, err := r.sendControl(ctx, cmd)
	if err != nil {
		return ExecutionStatus{}, err
	}
	defer answer.Body.Close()
	if cmd.AnswerApproval != nil || cmd.AnswerSurface != nil {
		if answer.StatusCode != http.StatusNoContent {
			return ExecutionStatus{}, errInvalidControl
		}
		return ExecutionStatus{}, nil
	}
	if answer.StatusCode != http.StatusOK {
		return ExecutionStatus{}, errInvalidControl
	}
	body, err := controlBody(answer)
	if err != nil {
		return ExecutionStatus{}, err
	}
	s, err := readStatus(body, want)
	if err != nil {
		return ExecutionStatus{}, err
	}
	if cmd.Activate != nil && (s.State == Prepared || s.State == Aborted) ||
		cmd.Stop != nil && (s.State == Prepared || s.State == Active) {
		return ExecutionStatus{}, errInvalidControl
	}
	return s, nil
}

// Replay resumes strictly after the saved cursor. The writer can lose
// the stream on adoption, so EOF alone does not establish completion.
func (r *Runner) Replay(ctx context.Context, e Execution, after int64, each func(Event) error) error {
	if !e.valid() || after < 0 {
		return &ControlError{Reason: InvalidRequest}
	}
	return r.readEvents(ctx, uint64(after), each, func(ctx context.Context) (*http.Response, error) {
		answer, err := r.sendControl(ctx, command{Events: &replay{e, after}})
		if err != nil {
			return nil, err
		}
		kind, _, err := mime.ParseMediaType(answer.Header.Get("Content-Type"))
		if answer.StatusCode != http.StatusOK || err != nil || kind != "text/event-stream" {
			answer.Body.Close()
			return nil, errInvalidControl
		}
		return answer, nil
	})
}

func (r *Runner) sendControl(ctx context.Context, cmd command) (*http.Response, error) {
	req, err := r.request(ctx, http.MethodPost, "/control", cmd)
	if err != nil {
		return nil, err
	}
	if cmd.Events != nil {
		req.Header.Set("Accept", "text/event-stream")
	}
	// Do not let the transport replay a command or redirect its input to
	// another actor. Only the caller can decide how to recover a lost reply.
	req.GetBody = nil
	client := *r.http
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	answer, err := client.Do(req)
	if err != nil {
		return nil, r.cut(ctx, err)
	}
	if answer.StatusCode == http.StatusOK || answer.StatusCode == http.StatusNoContent {
		return answer, nil
	}
	defer answer.Body.Close()
	body, err := controlBody(answer)
	if err != nil {
		return nil, err
	}
	err = readRejection(answer.StatusCode, body)
	var refusal *ControlError
	if errors.As(err, &refusal) && refusal.Reason == Busy {
		if cmd.Prepare == nil || refusal.Current.Owner.SessionID != cmd.Prepare.Owner.SessionID ||
			refusal.Current.Owner.TurnSeq >= cmd.Prepare.Owner.TurnSeq || refusal.Current.Owner.TurnID == cmd.Prepare.Owner.TurnID {
			return nil, errInvalidControl
		}
	}
	return nil, err
}

func controlBody(answer *http.Response) ([]byte, error) {
	kind, _, err := mime.ParseMediaType(answer.Header.Get("Content-Type"))
	if err != nil || kind != "application/json" {
		return nil, errInvalidControl
	}
	body, err := io.ReadAll(io.LimitReader(answer.Body, eventLimit+1))
	if err != nil {
		return nil, err
	}
	if len(body) > eventLimit {
		return nil, errInvalidControl
	}
	return body, nil
}
