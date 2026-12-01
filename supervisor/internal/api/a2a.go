package api

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aext/structuredinput"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/google/uuid"

	"aviary/supervisor/events"
	"aviary/supervisor/store"
)

// What every agent supports of the optional features of the Agent2Agent
// (A2A) protocol, and the media types that an agent takes and gives.
var (
	a2aCapabilities = a2a.AgentCapabilities{
		Streaming:  true,
		Extensions: []a2a.AgentExtension{structuredinput.NewExtension(structuredinput.DefaultDraft), a2uiSupport, activitySupport},
	}
	// Besides text, an agent takes the answer to an approval request as
	// data, and asks for it with data.
	a2aOutputs = []string{"text/plain", "application/json"}
	// It also takes files, of any type.
	a2aInputs = []string{"text/plain", "application/json", "application/octet-stream"}
)

// How many tasks a page of a list has by default and at most, as the
// protocol has it.
const (
	defaultListedTasks = 50
	maxListedTasks     = 100
)

// agentKey is the context key of the agent that an A2A request is for.
type agentKey struct{}

func agentOf(ctx context.Context) store.Agent {
	agent, _ := ctx.Value(agentKey{}).(store.Agent)
	return agent
}

// serveAgents registers the address at which each agent is an agent of the
// A2A protocol, /a2a/agents/{aid}: the card below the address, the JSON-RPC
// binding at the address and the HTTP+JSON binding below it. A session is a
// context of the protocol, and a turn is a task.
func (a *api) serveAgents(mux *http.ServeMux) {
	// The handler checks the parts of a message itself: a file may be of
	// any type.
	enforcer, err := a2asrv.NewAgentCardEnforcer(&a2a.AgentCard{Capabilities: a2aCapabilities})
	if err != nil {
		panic(err)
	}
	// The sanitizer logs an error that is not an A2A error, and tells the
	// client only that the request failed.
	served := &a2asrv.InterceptedHandler{
		Handler:      a2aHandler{a},
		Interceptors: []a2asrv.CallInterceptor{a2asrv.NewErrorSanitizer(), enforcer},
	}
	// A silent stream gets comments, as the change streams of the API do.
	alive := a2asrv.WithTransportKeepAlive(keepalive)
	mux.Handle("GET /a2a/agents/{aid}/.well-known/agent-card.json", a.forAgent(handler(a.agentCard)))
	mux.Handle("POST /a2a/agents/{aid}", a.forAgent(a2asrv.NewJSONRPCHandler(served, alive)))
	mux.Handle("/a2a/agents/{aid}/", a.forAgent(a2asrv.NewRESTHandler(served, alive)))
}

// forAgent passes on the requests of callers that may view the project of
// the agent named by the path value aid, with the agent in the request's
// context and without the agent's address in the request's path.
func (a *api) forAgent(next http.Handler) http.Handler {
	return handler(func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "aid")
		if err != nil {
			return err
		}
		agent, err := a.store.Agent(r.Context(), id)
		if err != nil {
			return err
		}
		if r, err = a.admit(r, agent.ProjectID, needs{projectView}); err != nil {
			return err
		}
		r.Body = http.MaxBytesReader(w, r.Body, a.driver.MaxMessageBytes())
		ctx := context.WithValue(r.Context(), agentKey{}, agent)
		r = r.WithContext(context.WithValue(ctx, addressKey{}, a.addressFor(r)))
		http.StripPrefix("/a2a/agents/"+r.PathValue("aid"), next).ServeHTTP(w, r)
		return nil
	})
}

// a2aHandler serves the operations of the A2A protocol for the agent of the
// request's context.
type a2aHandler struct {
	*api
}

var _ a2asrv.RequestHandler = a2aHandler{}

// errNoTask is the error for a task that does not exist, is not the agent's,
// or that the caller may not read.
var errNoTask = a2a.NewError(a2a.ErrTaskNotFound, "no such task")

// coded returns the A2A error of the kind for a refusal. The protocol's
// errors are fewer than the refusals, so the error also names its refusal:
// by a code, in the metadata of its ErrorInfo. A refusal that the API under
// /v1 makes too has the code of the API's error.
func coded(kind error, message, code string) *a2a.Error {
	return a2a.NewError(kind, message).WithErrorInfoMeta(map[string]string{"code": code})
}

// refused returns the A2A error for an error that refuses a request. Any
// other error is returned as it is, and the client is told only that the
// request failed.
func refused(err error) error {
	var failure *apiError
	switch {
	case errors.As(err, &failure) && failure.status == http.StatusForbidden:
		return coded(a2a.ErrUnauthorized, failure.Message, failure.Code)
	case errors.As(err, &failure) && failure.status == http.StatusBadRequest:
		return coded(a2a.ErrInvalidParams, failure.Message, failure.Code)
	case errors.Is(err, store.ErrSessionBusy):
		return coded(a2a.ErrUnsupportedOperation, "the context has a task that has not ended", errSessionBusy.Code)
	case errors.Is(err, store.ErrSessionEnded):
		return coded(a2a.ErrUnsupportedOperation, "the context has ended", errSessionOver.Code)
	case errors.Is(err, store.ErrAgentDeleted):
		return coded(a2a.ErrUnsupportedOperation, "the agent is deleted", errAgentGone.Code)
	case errors.Is(err, store.ErrQueueFull):
		return coded(a2a.ErrServerError, "too many tasks are queued; retry later", "queue_full")
	case err == errTurnEnded:
		return coded(a2a.ErrTaskNotCancelable, "the task has ended", "turn_ended")
	case errors.Is(err, store.ErrUnknownAttachment):
		return errUnattached
	}
	return err
}

// SendMessage takes the message as accept does, and returns the turn's
// task: once the turn has ended or waits for the answer to an approval
// request, or at once if the request asks for that.
func (h a2aHandler) SendMessage(ctx context.Context, request *a2a.SendMessageRequest) (a2a.SendMessageResult, error) {
	turn, again, err := h.accept(ctx, request)
	if err != nil {
		return nil, err
	}
	config := request.Config
	if config == nil {
		config = &a2a.SendMessageConfig{}
	}
	if again == nil && !config.ReturnImmediately {
		if turn, err = h.until(ctx, turn, true); err != nil {
			return nil, err
		}
	}
	task, err := h.task(ctx, turn, config.HistoryLength)
	if err == nil && again != nil {
		task.Status = *again
	}
	return task, err
}

// SendStreamingMessage takes the message as accept does, and streams the
// turn's task and what happens in the turn until it has ended or waits for
// the answer to an approval request.
func (h a2aHandler) SendStreamingMessage(ctx context.Context, request *a2a.SendMessageRequest) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		turn, again, err := h.accept(ctx, request)
		if err != nil {
			yield(nil, err)
			return
		}
		var history *int
		if request.Config != nil {
			history = request.Config.HistoryLength
		}
		if again != nil {
			task, err := h.task(ctx, turn, history)
			if err == nil {
				task.Status = *again
			}
			yield(task, err)
			return
		}
		h.stream(ctx, turn, history, yield)
	}
}

// accept takes the request's message and returns its turn. A message to a
// task answers the request for whose answer the task's turn waits: if the
// answer is not taken, accept also returns the status that asks again. Any
// other message is queued as the next turn of its context's session, or of a
// new session if it names no context.
func (h a2aHandler) accept(ctx context.Context, request *a2a.SendMessageRequest) (store.Turn, *a2a.TaskStatus, error) {
	message := request.Message
	switch {
	case message == nil:
		return store.Turn{}, nil, a2a.NewError(a2a.ErrInvalidParams, "message is required")
	case message.ID == "":
		return store.Turn{}, nil, a2a.NewError(a2a.ErrInvalidParams, "message.messageId is required")
	case message.TaskID != "":
		return h.answer(ctx, message)
	}
	sent, err := h.carriedBy(ctx, message)
	if err != nil {
		return store.Turn{}, nil, err
	}
	session, err := h.sessionOf(ctx, message.ContextID)
	if err != nil {
		return store.Turn{}, nil, err
	}
	var action json.RawMessage
	if sent.action != nil {
		if action, err = h.actionOf(ctx, session.ID, *sent.action); err != nil {
			return store.Turn{}, nil, refused(err)
		}
	}
	attachments, err := h.attach(ctx, session, sent.files)
	if err != nil {
		return store.Turn{}, nil, err
	}
	turn, err := h.driver.Accept(ctx, session.ID, callerIn(ctx).id, store.Message{
		ID: message.ID, Text: sent.text, Attachments: attachments, Links: sent.links, Action: action, Surfaces: shows(message),
	})
	if err != nil {
		return store.Turn{}, nil, refused(err)
	}
	h.queued(ctx, turn)
	return turn, nil, nil
}

// queued publishes the queue position of a turn that was just accepted, and
// has the driver dispatch queued turns soon.
func (h a2aHandler) queued(ctx context.Context, turn store.Turn) {
	// The turn is accepted once stored, so failing to publish its position
	// does not fail the request. A turn dispatched in the meantime has no
	// position.
	err := h.store.AnnounceQueue(ctx, func(queued []uuid.UUID) error {
		if position := slices.Index(queued, turn.ID); position >= 0 {
			return h.events.AppendQueued(ctx, turn.ID, position+1)
		}
		return nil
	})
	if err != nil {
		slog.ErrorContext(ctx, "publish turn event", "turn", turn.ID, "event", events.TurnQueued, "error", err)
	}
	h.driver.Wake()
}

// answer takes the message as the answer to a request for which the turn of
// the message's task waits, an approval request or a call that waits on a
// surface, and returns the turn: to the request that the message names, or
// else to the oldest. The first answer stands. If the message does not
// answer the request, answer also returns the status that asks again.
func (h a2aHandler) answer(ctx context.Context, message *a2a.Message) (store.Turn, *a2a.TaskStatus, error) {
	turn, err := h.readable(ctx, message.TaskID)
	if err != nil {
		return store.Turn{}, nil, err
	}
	if message.ContextID != "" && message.ContextID != turn.SessionID.String() {
		return store.Turn{}, nil, a2a.NewError(a2a.ErrInvalidParams, "message.contextId is not the context of the task")
	}
	session, err := h.store.Session(ctx, turn.SessionID)
	if err != nil {
		return store.Turn{}, nil, err
	}
	if err := h.mayWith(ctx, session, turn.CreatedBy, controls); err != nil {
		return store.Turn{}, nil, refused(err)
	}
	if turn.EndedAt != nil {
		return store.Turn{}, nil, coded(a2a.ErrUnsupportedOperation, "the task has ended", "turn_ended")
	}
	requests, err := h.store.Waiting(ctx, turn.ID)
	if err != nil {
		return store.Turn{}, nil, err
	}
	waiting, err := addressed(requests, message)
	switch {
	case err != nil:
		return store.Turn{}, nil, err
	case waiting == nil:
		return store.Turn{}, nil, a2a.NewError(a2a.ErrUnsupportedOperation, "the task waits for no answer")
	}
	task := &a2a.Task{ID: a2a.TaskID(turn.ID.String()), ContextID: turn.SessionID.String()}
	var answered bool
	if waiting.surface != "" {
		given, again, err := waiting.heard(task, message)
		if err != nil || again != nil {
			return turn, again, err
		}
		_, answered, err = h.store.AnswerSurface(ctx, turn.ID, waiting.surface, given, callerIn(ctx).id)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return store.Turn{}, nil, err
		}
	} else {
		option, again, err := waiting.chosen(ctx, task, message)
		if err != nil || again != nil {
			return turn, again, err
		}
		if answered, err = h.store.AnswerApproval(ctx, turn.ID, waiting.ID, option, callerIn(ctx).id); err != nil {
			return store.Turn{}, nil, err
		}
	}
	if answered {
		// If the announcement fails, the Supervisor that follows the turn
		// finds the answer later.
		if err := h.events.AnnounceAnswer(ctx, turn.ID); err != nil {
			slog.ErrorContext(ctx, "announce approval answer", "turn", turn.ID, "error", err)
		}
	}
	return turn, nil, nil
}

// waiting returns the oldest request for whose answer the turn waits, an
// approval request or a call that waits on a surface, or nil if the turn
// waits for none.
func (h a2aHandler) waiting(ctx context.Context, turn store.Turn) (*asked, error) {
	if turn.EndedAt != nil {
		return nil, nil
	}
	requests, err := h.store.Waiting(ctx, turn.ID)
	if err != nil {
		return nil, err
	}
	return oldest(requests)
}

// addressed returns the request that the message answers, of those that
// wait: the one that it names, an approval request with the ID of a
// structured input or a call with the surface of an action, or else the
// oldest. A message that names a request which does not wait is for the
// oldest, which refuses it. addressed returns nil if no request waits.
func addressed(requests []store.Approval, message *a2a.Message) (*asked, error) {
	for _, part := range message.Parts {
		var named func(store.Approval) bool
		if input, tagged := structuredinput.GetPartMetadata(part); tagged && input.Type == structuredinput.PartTypeStructuredInput && input.ID != "" {
			named = func(request store.Approval) bool {
				return request.Kind == store.AskedApproval && request.ID == input.ID
			}
		} else if action, acts := acting(part); acts {
			named = func(request store.Approval) bool {
				return request.Kind == store.AskedSurface && store.SurfaceOf(request.Request) == action["surfaceId"]
			}
		} else {
			continue
		}
		if at := slices.IndexFunc(requests, named); at >= 0 {
			return waitingFor(requests[at])
		}
		break
	}
	return oldest(requests)
}

// oldest returns the first of the requests that wait, as a task asks for its
// answer, or nil if none waits.
func oldest(requests []store.Approval) (*asked, error) {
	if len(requests) == 0 {
		return nil, nil
	}
	return waitingFor(requests[0])
}

// textOf returns the text of the message: its text parts, with a blank line
// between them.
func textOf(message *a2a.Message) string {
	var texts []string
	for _, part := range message.Parts {
		if text := part.Text(); text != "" {
			texts = append(texts, text)
		}
	}
	return strings.Join(texts, "\n\n")
}

// sessionOf returns the session that the context ID names, to which the
// caller may send messages, or a new session of the caller if the ID is
// empty.
func (h a2aHandler) sessionOf(ctx context.Context, contextID string) (store.Session, error) {
	if contextID == "" {
		if !holdsIn(ctx, sessionsRun) {
			return store.Session{}, refused(lacks(sessionsRun))
		}
		session, err := h.store.CreateSession(ctx, agentOf(ctx).ID, callerIn(ctx).id, "", nil)
		return session, refused(err)
	}
	session, found, err := h.sessionIn(ctx, contextID)
	switch {
	case err != nil:
		return store.Session{}, err
	case !found:
		return store.Session{}, a2a.NewError(a2a.ErrInvalidParams, "message.contextId is not a context of the agent")
	}
	return session, refused(h.mayWith(ctx, session, uuid.Nil, sends))
}

// sessionIn returns the session that the context ID names, if it names a
// session of the agent.
func (h a2aHandler) sessionIn(ctx context.Context, contextID string) (store.Session, bool, error) {
	id, err := uuid.Parse(contextID)
	if err != nil {
		return store.Session{}, false, nil
	}
	session, err := h.store.Session(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound), err == nil && session.AgentID != agentOf(ctx).ID:
		return store.Session{}, false, nil
	case err != nil:
		return store.Session{}, false, err
	}
	return session, true, nil
}

// untilStopping returns a context that is done when ctx is, or when the
// Supervisor stops.
func (h a2aHandler) untilStopping(ctx context.Context) (context.Context, context.CancelFunc) {
	waiting, cancel := context.WithCancel(ctx)
	go func() {
		select {
		case <-h.closing:
			cancel()
		case <-waiting.Done():
		}
	}()
	return waiting, cancel
}

// until waits until the turn has ended, or, if asks, until it waits for the
// answer to an approval request, and returns the turn as it is then. It
// returns the turn as it is if the Supervisor stops first.
func (h a2aHandler) until(ctx context.Context, turn store.Turn, asks bool) (store.Turn, error) {
	waiting, cancel := h.untilStopping(ctx)
	defer cancel()
	after := events.Start
	for turn.EndedAt == nil {
		batch, err := h.events.Read(waiting, turn.ID, after, keepalive)
		stopping := false
		select {
		case <-h.closing:
			stopping = true
		default:
		}
		if err != nil && !stopping {
			return turn, err
		}
		// Nothing more follows a turn's last event, and a silent turn may
		// have ended without one.
		over := stopping || len(batch) == 0
		for _, event := range batch {
			after = event.ID
			switch {
			case events.IsLast(event.Type):
				over = true
			case asks && (event.Type == events.ApprovalRequested || event.Type == events.SurfaceWaiting):
				// The request is stored before its event is written, and
				// may have its answer by now.
				asked, err := h.waiting(ctx, turn)
				if err != nil {
					return turn, err
				}
				if asked != nil {
					// The turn may have started since it was read.
					return h.store.Turn(ctx, turn.ID)
				}
			}
		}
		if !over {
			continue
		}
		// A turn's record ends before its last event is written, and has
		// ended even if the event log lacks that event.
		if turn, err = h.store.Turn(ctx, turn.ID); err != nil || stopping {
			return turn, err
		}
	}
	return turn, nil
}

// stream sends the turn's task as it is, and then what happens in the turn
// until it has ended or waits for a person: the task's status as it changes,
// and what the agent says as chunks of the response artifact, which a client
// appends to what the task has. A caller of the activity extension also gets
// each event of the turn: with the event of the stream that tells it, or
// else with one that repeats the task's status. The stream ends early if the
// Supervisor stops.
func (h a2aHandler) stream(ctx context.Context, turn store.Turn, history *int, yield func(a2a.Event, error) bool) {
	activity := tellsActivity(ctx)
	record, after, err := h.events.Record(ctx, turn.ID)
	if err != nil {
		yield(nil, err)
		return
	}
	// The turn is read after its events, so that its state is not older
	// than they are.
	if turn, err = h.store.Turn(ctx, turn.ID); err != nil {
		yield(nil, err)
		return
	}
	if turn.EndedAt != nil {
		yield(h.task(ctx, turn, history))
		return
	}
	items, err := record.Items()
	if err != nil {
		yield(nil, err)
		return
	}
	requests, err := h.store.Waiting(ctx, turn.ID)
	if err != nil {
		yield(nil, err)
		return
	}
	asked, err := oldest(requests)
	if err != nil {
		yield(nil, err)
		return
	}
	attached, err := h.store.TurnAttachments(ctx, []uuid.UUID{turn.ID})
	if err != nil {
		yield(nil, err)
		return
	}
	task := taskOf(turn, sentIn(turn, attached[turn.ID], addressIn(ctx)), items, asked)
	if activity {
		if task.Metadata, err = recorded(turn, attached[turn.ID], items, requests, record.Position(), true); err != nil {
			yield(nil, err)
			return
		}
	}
	if !yield(recent(task, history), nil) || asked != nil {
		return
	}
	said := len(task.Artifacts) > 0

	waiting, cancel := h.untilStopping(ctx)
	defer cancel()
	for {
		batch, err := h.events.Read(waiting, turn.ID, after, keepalive)
		if waiting.Err() != nil {
			// The client is gone, or it subscribes to the task again, at a
			// Supervisor that does not stop.
			return
		}
		if err != nil {
			yield(nil, err)
			return
		}
		// Nothing more follows a turn's last event, and a silent turn may
		// have ended without one.
		over := len(batch) == 0
		for _, event := range batch {
			after = event.ID
			// told is the event of the stream that tells the turn's event,
			// if one does, and begins whether the turn's event begins an
			// item.
			var told a2a.Event
			begins := false
			switch {
			case events.IsLast(event.Type):
				// The task's last status tells it.
				over = true
				continue
			case event.Type == events.TurnRewound:
				// What the agent said follows again, and replaces what the
				// task has.
				record, said = events.NewRecord(), false
			case event.Type == events.TurnStarted:
				started, err := h.store.Turn(ctx, turn.ID)
				if err != nil {
					yield(nil, err)
					return
				}
				// The turn may have ended by now. Its status here is that
				// of when it ran, and its last one ends the stream.
				started.State, started.EndedAt = store.TurnRunning, nil
				turn = started
				told = statusEvent(turn, task, nil)
			case event.Type == events.SurfaceUpdate:
				if _, err := record.Add(event.Type, event.Data); err != nil {
					slog.WarnContext(ctx, "skip invalid turn event", "turn", turn.ID, "event", event.ID, "error", err)
					continue
				}
				// The agent drew on a surface: a message of the task, which
				// goes on working.
				var update struct {
					Message json.RawMessage `json:"message"`
				}
				// The record has just read the event.
				_ = json.Unmarshal([]byte(event.Data), &update)
				shown := statusEvent(turn, task, nil)
				// Each of a surface's messages is a message of its own here.
				shown.Status.Message = surfaceOf(turn, task, "event "+event.ID, []json.RawMessage{update.Message})
				told = shown
			case event.Type == events.ApprovalRequested || event.Type == events.SurfaceWaiting:
				if _, err := record.Add(event.Type, event.Data); err != nil {
					slog.WarnContext(ctx, "skip invalid turn event", "turn", turn.ID, "event", event.ID, "error", err)
				}
				// The request is stored before its event is written, and
				// may have its answer by now. The stream of a task ends
				// where the task waits for a person.
				asked, err := h.waiting(ctx, turn)
				if err != nil {
					yield(nil, err)
					return
				}
				if asked != nil {
					var asks a2a.Event = statusEvent(turn, task, asked)
					if activity {
						asks = telling(asks, event.Type, event.Data, false)
					}
					yield(asks, nil)
					return
				}
			default:
				delta, err := record.Add(event.Type, event.Data)
				if err != nil {
					// The turn's record skips the event too.
					slog.WarnContext(ctx, "skip invalid turn event", "turn", turn.ID, "event", event.ID, "error", err)
				}
				begins = delta.Begins
				if delta.Text != "" && !delta.Thought {
					if delta.Begins && said {
						delta.Text = "\n\n" + delta.Text
					}
					chunk := a2a.NewArtifactUpdateEvent(task, responseArtifact, a2a.NewTextPart(delta.Text))
					chunk.Artifact.Name, chunk.Append = responseArtifact, said
					said = true
					told = chunk
				}
			}
			if activity {
				if told == nil {
					// The turn's event has none of its own in the stream.
					told = statusEvent(turn, task, nil)
				}
				told = telling(told, event.Type, event.Data, begins)
			}
			if told != nil && !yield(told, nil) {
				return
			}
		}
		if !over {
			continue
		}
		// A turn's record ends before its last event is written, and has
		// ended even if the event log lacks that event.
		if turn, err = h.store.Turn(ctx, turn.ID); err != nil {
			yield(nil, err)
			return
		}
		if turn.EndedAt != nil {
			var ended a2a.Event = statusEvent(turn, task, nil)
			if activity {
				eventType, data := lastOf(turn)
				ended = telling(ended, eventType, data, false)
			}
			yield(ended, nil)
			return
		}
	}
}

// GetTask returns the task of a turn that the caller may read.
func (h a2aHandler) GetTask(ctx context.Context, request *a2a.GetTaskRequest) (*a2a.Task, error) {
	turn, err := h.readable(ctx, request.ID)
	if err != nil {
		return nil, err
	}
	return h.task(ctx, turn, request.HistoryLength)
}

// readable returns the turn of the task, if it is a turn of the agent that
// the caller may read.
func (h a2aHandler) readable(ctx context.Context, task a2a.TaskID) (store.Turn, error) {
	id, err := uuid.Parse(string(task))
	if err != nil {
		return store.Turn{}, errNoTask
	}
	turn, err := h.store.Turn(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.Turn{}, errNoTask
	}
	if err != nil {
		return store.Turn{}, err
	}
	session, err := h.store.Session(ctx, turn.SessionID)
	if err != nil {
		return store.Turn{}, err
	}
	if session.AgentID != agentOf(ctx).ID {
		return store.Turn{}, errNoTask
	}
	var failure *apiError
	if err := h.mayWith(ctx, session, turn.CreatedBy, reads); errors.As(err, &failure) {
		// A caller is not told of the tasks that it may not read.
		return store.Turn{}, errNoTask
	} else if err != nil {
		return store.Turn{}, err
	}
	return turn, nil
}

// task returns the turn's task with the last history messages, or with all
// of them if history is nil.
func (h a2aHandler) task(ctx context.Context, turn store.Turn, history *int) (*a2a.Task, error) {
	tasks, err := h.tasks(ctx, []store.Turn{turn}, true, history)
	if err != nil {
		return nil, err
	}
	return tasks[0], nil
}

// tasks returns the tasks of the turns, with their artifacts if artifacts,
// and with the last history messages, or with all of them if history is nil.
// For a caller of the activity extension, each task has its turn's record,
// with the turn's items if artifacts.
func (h a2aHandler) tasks(ctx context.Context, turns []store.Turn, artifacts bool, history *int) ([]*a2a.Task, error) {
	activity := tellsActivity(ctx)
	var ended []uuid.UUID
	for _, turn := range turns {
		if artifacts && turn.EndedAt != nil {
			ended = append(ended, turn.ID)
		}
	}
	var stored map[uuid.UUID][]json.RawMessage
	if len(ended) > 0 {
		var err error
		if stored, err = h.store.TurnItems(ctx, ended); err != nil {
			return nil, err
		}
	}
	ids := make([]uuid.UUID, len(turns))
	for i, turn := range turns {
		ids[i] = turn.ID
	}
	var attached map[uuid.UUID][]store.Attachment
	if activity || history == nil || *history > 0 {
		var err error
		if attached, err = h.store.TurnAttachments(ctx, ids); err != nil {
			return nil, err
		}
	}
	tasks := make([]*a2a.Task, len(turns))
	for i, turn := range turns {
		items := stored[turn.ID]
		var requests []store.Approval
		if turn.EndedAt == nil && turn.StartedAt != nil {
			var err error
			if requests, err = h.store.Waiting(ctx, turn.ID); err != nil {
				return nil, err
			}
			// The items of a turn are stored when it ends. Until then they
			// are what its events amount to.
			if artifacts {
				if items, err = h.events.Items(ctx, turn.ID); err != nil {
					return nil, err
				}
			}
		}
		asked, err := oldest(requests)
		if err != nil {
			return nil, err
		}
		tasks[i] = recent(taskOf(turn, sentIn(turn, attached[turn.ID], addressIn(ctx)), items, asked), history)
		if activity {
			position := 0
			if turn.State == store.TurnQueued {
				// The record of a turn does not have its place in the
				// queue, which its events tell.
				told, _, err := h.events.Record(ctx, turn.ID)
				if err != nil {
					return nil, err
				}
				position = told.Position()
			}
			if tasks[i].Metadata, err = recorded(turn, attached[turn.ID], items, requests, position, artifacts); err != nil {
				return nil, err
			}
		}
	}
	return tasks, nil
}

// recent returns the task with the last history messages, or with all of
// them if history is nil.
func recent(task *a2a.Task, history *int) *a2a.Task {
	if history != nil {
		task.History = task.History[max(len(task.History)-max(*history, 0), 0):]
	}
	return task
}

// ListTasks lists the tasks of a context that the caller may read, the
// turns of its session, newest first and a page at a time: all of them, or
// those in a state or with a status after a time. A context that the caller
// may not read has none.
func (h a2aHandler) ListTasks(ctx context.Context, request *a2a.ListTasksRequest) (*a2a.ListTasksResponse, error) {
	size, cursor := request.PageSize, math.MaxInt32
	switch {
	case request.ContextID == "":
		return nil, a2a.NewError(a2a.ErrUnsupportedOperation, "contextId is required: the agent lists the tasks of one context")
	case size == 0:
		size = defaultListedTasks
	case size < 1 || size > maxListedTasks:
		return nil, a2a.NewError(a2a.ErrInvalidParams, "pageSize must be between 1 and 100")
	}
	if request.PageToken != "" {
		var err error
		if cursor, err = strconv.Atoi(request.PageToken); err != nil || cursor < 1 {
			return nil, a2a.NewError(a2a.ErrInvalidParams, "pageToken is not the token of a page")
		}
	}
	listed := &a2a.ListTasksResponse{Tasks: []*a2a.Task{}, PageSize: size}
	session, found, err := h.sessionIn(ctx, request.ContextID)
	if err != nil {
		return nil, err
	}
	if found {
		var failure *apiError
		if err := h.mayWith(ctx, session, uuid.Nil, reads); errors.As(err, &failure) {
			found = false
		} else if err != nil {
			return nil, err
		}
	}
	if !found {
		return listed, nil
	}

	// A session takes its next message once its last turn has ended, so
	// its turns are in the order of their statuses' times. Without a
	// filter, the tasks are as many as the turns, and only the page is
	// read. With one, the turns are read from the newest, to count the
	// tasks that pass it.
	filtered := request.Status != a2a.TaskStateUnspecified || request.StatusTimestampAfter != nil
	before, batch := cursor, size+1
	if filtered {
		before, batch = math.MaxInt32, maxListedTasks
	} else {
		last, err := h.store.LastTurns(ctx, []uuid.UUID{session.ID})
		if err != nil {
			return nil, err
		}
		listed.TotalSize = last[session.ID].Seq
	}
	var page []store.Turn
	more := false
read:
	for {
		turns, err := h.store.Turns(ctx, session.ID, before, batch)
		if err != nil {
			return nil, err
		}
		for _, turn := range turns {
			before = turn.Seq
			state, at := stateOf(turn), since(turn)
			if filtered && turn.EndedAt == nil && turn.StartedAt != nil {
				asked, err := h.waiting(ctx, turn)
				if err != nil {
					return nil, err
				}
				if asked != nil {
					state, at = a2a.TaskStateInputRequired, asked.at()
				}
			}
			if after := request.StatusTimestampAfter; after != nil && !at.After(*after) {
				break read
			}
			if request.Status != a2a.TaskStateUnspecified && state != request.Status {
				continue
			}
			if filtered {
				listed.TotalSize++
			}
			switch {
			case turn.Seq >= cursor:
			case len(page) < size:
				page = append(page, turn)
			default:
				more = true
				if !filtered {
					break read
				}
			}
		}
		if len(turns) < batch {
			break
		}
	}
	if more {
		listed.NextPageToken = strconv.Itoa(page[len(page)-1].Seq)
	}
	listed.Tasks, err = h.tasks(ctx, page, request.IncludeArtifacts, request.HistoryLength)
	return listed, err
}

// CancelTask cancels the turn of a task that the caller may read, and
// returns the task: once the turn has ended, if it runs. Cancelling a
// cancelled task returns it as it is.
func (h a2aHandler) CancelTask(ctx context.Context, request *a2a.CancelTaskRequest) (*a2a.Task, error) {
	turn, err := h.readable(ctx, request.ID)
	if err != nil {
		return nil, err
	}
	session, err := h.store.Session(ctx, turn.SessionID)
	if err != nil {
		return nil, err
	}
	if err := h.mayWith(ctx, session, turn.CreatedBy, controls); err != nil {
		return nil, refused(err)
	}
	turn, stopping, err := h.cancel(ctx, turn.ID)
	if err != nil {
		return nil, refused(err)
	}
	if stopping {
		if turn, err = h.until(ctx, turn, false); err != nil {
			return nil, err
		}
	}
	return h.task(ctx, turn, nil)
}

// errTurnEnded means that a turn has ended, and not because it was cancelled.
var errTurnEnded = errors.New("the turn has ended")

// cancel cancels the turn, and reports whether the turn runs and was asked
// to stop, to end later. A queued turn ends at once, and a cancelled turn
// stays as it is. A turn that ended otherwise returns errTurnEnded.
func (h a2aHandler) cancel(ctx context.Context, id uuid.UUID) (store.Turn, bool, error) {
	turn, unended, err := h.store.CancelTurn(ctx, id)
	switch {
	case err != nil:
		return store.Turn{}, false, err
	case !unended && turn.State != store.TurnCancelled:
		return store.Turn{}, false, errTurnEnded
	case !unended:
	case turn.State == store.TurnCancelled:
		h.driver.Ended(ctx, turn)
		h.driver.QueueMoved()
	default:
		// If the announcement fails, the Supervisor that follows the turn
		// finds the cancellation later.
		if err := h.events.AnnounceCancel(ctx, turn.ID); err != nil {
			slog.ErrorContext(ctx, "announce turn cancellation", "turn", turn.ID, "error", err)
		}
		return turn, true, nil
	}
	return turn, false, nil
}

// SubscribeToTask streams the task of a turn that the caller may read and
// that has not ended, and what happens in the turn until it has.
func (h a2aHandler) SubscribeToTask(ctx context.Context, request *a2a.SubscribeToTaskRequest) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		turn, err := h.readable(ctx, request.ID)
		switch {
		case err != nil:
			yield(nil, err)
		case turn.EndedAt != nil:
			yield(nil, coded(a2a.ErrUnsupportedOperation, "the task has ended", "turn_ended"))
		default:
			h.stream(ctx, turn, nil, yield)
		}
	}
}

func (h a2aHandler) GetTaskPushConfig(context.Context, *a2a.GetTaskPushConfigRequest) (*a2a.PushConfig, error) {
	return nil, a2a.ErrPushNotificationNotSupported
}

func (h a2aHandler) ListTaskPushConfigs(context.Context, *a2a.ListTaskPushConfigRequest) (*a2a.ListTaskPushConfigResponse, error) {
	return nil, a2a.ErrPushNotificationNotSupported
}

func (h a2aHandler) CreateTaskPushConfig(context.Context, *a2a.PushConfig) (*a2a.PushConfig, error) {
	return nil, a2a.ErrPushNotificationNotSupported
}

func (h a2aHandler) DeleteTaskPushConfig(context.Context, *a2a.DeleteTaskPushConfigRequest) error {
	return a2a.ErrPushNotificationNotSupported
}

func (h a2aHandler) GetExtendedAgentCard(context.Context, *a2a.GetExtendedAgentCardRequest) (*a2a.AgentCard, error) {
	return nil, a2a.ErrUnsupportedOperation
}
