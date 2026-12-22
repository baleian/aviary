package api

import (
	"context"
	"errors"
	"log/slog"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aext/structuredinput"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

// An explicit target never falls through to another question. Only an
// unaddressed message is for the oldest unanswered request.
func addressed(requests []turnrecord.Request, message *a2a.Message) *turnrecord.Request {
	var id, surface string
	_, renderer := message.Metadata[a2uiCapabilities]
	for _, part := range message.Parts {
		input, tagged := structuredinput.GetPartMetadata(part)
		if tagged && input.Type == structuredinput.PartTypeStructuredInput {
			if id != "" || input.ID == "" {
				return nil
			}
			id = input.ID
		}
		data, ok := part.Content.(a2a.Data)
		if !ok {
			continue
		}
		if _, ok := part.Metadata[a2uiCapabilities]; ok {
			renderer = true
		}
		fields, _ := data.Value.(map[string]any)
		if value, ok := fields["surface"]; ok {
			if id != "" {
				return nil
			}
			target, _ := value.(map[string]any)
			surface, _ = target["id"].(string)
			id, _ = target["request"].(string)
			if surface == "" || id == "" {
				return nil
			}
		}
	}
	if actions := actionsIn(message); len(actions) != 0 {
		// Without a request ID, let the only waiting surface explain
		// a misaddressed button. An explicit request must match exactly.
		if id == "" && len(actions) == 1 && len(requests) == 1 && requests[0].Waiting() && requests[0].Surface != "" {
			return &requests[0]
		}
		on, _ := actions[0]["surfaceId"].(string)
		if on == "" || (id != "" && on != surface) {
			return nil
		}
		surface = on
	}
	_, edited := message.Metadata[a2uiData]
	for i := range requests {
		q := &requests[i]
		if !q.Waiting() {
			continue
		}
		switch {
		case id != "":
			if q.ID == id && q.Surface == surface {
				return q
			}
		case surface != "":
			if q.Surface == surface {
				return q
			}
		case edited:
			data := surfaceData(message)
			if _, ok := data[q.Surface]; ok && len(data) == 1 && q.Surface != "" {
				return q
			}
		case renderer && q.Surface == "":
			// A renderer's free text may be a reply to a closed surface.
			return nil
		default:
			return q
		}
	}
	return nil
}

func answerFor(ctx context.Context, turn store.Turn, target *turnrecord.Request, message *a2a.Message) (turnrecord.Answer, *a2a.TaskStatus, error) {
	var answer turnrecord.Answer
	if target == nil {
		return answer, nil, a2a.NewError(a2a.ErrUnsupportedOperation, "the task waits for no answer")
	}
	waiting, err := askingFor(*target)
	if err != nil {
		return answer, nil, err
	}
	task := &a2a.Task{ID: a2a.TaskID(turn.ID.String()), ContextID: turn.SessionID.String()}
	var again *a2a.TaskStatus
	if waiting.surface != "" {
		answer.Reply, again, err = waiting.heard(task, message)
	} else {
		answer.OptionID, again, err = waiting.chosen(ctx, task, message)
	}
	if again != nil && again.Message != nil {
		again.Message.ID = waiting.messageID(turn)
	}
	return answer, again, err
}

func (h a2aHandler) answer(ctx context.Context, message *a2a.Message) (store.Turn, *a2a.TaskStatus, error) {
	turn, err := h.answerTurn(ctx, message)
	if err != nil {
		return store.Turn{}, nil, err
	}
	if turn.CancelRequestedAt != nil || turn.Failure != nil {
		return store.Turn{}, nil, a2a.NewError(a2a.ErrUnsupportedOperation, "the task is stopping")
	}
	sent, err := sentOf(message)
	if err != nil {
		return store.Turn{}, nil, err
	}
	by := events.PersonOf(personOf(ctx), h.nameOf(ctx))
	// Read candidates first so a concurrent retry cannot move on to the
	// next question between checking the message ID and choosing a target.
	requests, err := h.store.OpenTurnRequests(ctx, turn.ID)
	if err != nil {
		return store.Turn{}, nil, err
	}
	prior, err := h.store.AnsweredRequest(ctx, turn.ID, sent, by)
	if err != nil {
		return store.Turn{}, nil, answerError(err)
	}
	if prior == "" {
		target := addressed(requests, message)
		answer, again, err := answerFor(ctx, turn, target, message)
		if err != nil || again != nil {
			return turn, again, err
		}
		answer.Message, answer.By = sent, by
		if err := h.driver.Answer(ctx, turn.ID, agentOf(ctx).Harness, *target, answer); err != nil {
			return store.Turn{}, nil, answerError(err)
		}
	}
	if err := h.events.AnnounceAnswer(ctx, turn.ID); err != nil {
		slog.WarnContext(ctx, "announce accepted answer", "turn", turn.ID, "error", err)
	}
	return turn, nil, nil
}

func answerError(err error) error {
	if errors.Is(err, store.ErrNotOwner) {
		return errNotOwnContext
	}
	if errors.Is(err, store.ErrChanged) {
		return a2a.NewError(a2a.ErrUnsupportedOperation, "the answer conflicts with an earlier message or a closed request")
	}
	return err
}
