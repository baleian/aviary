package api

import (
	"context"
	"errors"
	"iter"
	"net/http"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/google/uuid"

	"aviary/supervisor/events"
	"aviary/supervisor/store"
)

// What every agent supports of the optional features of the Agent2Agent
// (A2A) protocol, and the media types that an agent takes and gives.
var (
	a2aCapabilities = a2a.AgentCapabilities{}
	a2aModes        = []string{"text/plain"}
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
	enforcer, err := a2asrv.NewAgentCardEnforcer(&a2a.AgentCard{Capabilities: a2aCapabilities, DefaultInputModes: a2aModes})
	if err != nil {
		// The media types are constants.
		panic(err)
	}
	// The sanitizer logs an error that is not an A2A error, and tells the
	// client only that the request failed.
	served := &a2asrv.InterceptedHandler{
		Handler:      a2aHandler{a},
		Interceptors: []a2asrv.CallInterceptor{a2asrv.NewErrorSanitizer(), enforcer},
	}
	mux.Handle("GET /a2a/agents/{aid}/.well-known/agent-card.json", a.forAgent(handler(a.agentCard)))
	mux.Handle("POST /a2a/agents/{aid}", a.forAgent(a2asrv.NewJSONRPCHandler(served)))
	mux.Handle("/a2a/agents/{aid}/", a.forAgent(a2asrv.NewRESTHandler(served)))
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
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		r = r.WithContext(context.WithValue(r.Context(), agentKey{}, agent))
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

// refused returns the A2A error for an error that refuses a request. Any
// other error is returned as it is, and the client is told only that the
// request failed.
func refused(err error) error {
	var failure *apiError
	switch {
	case errors.As(err, &failure) && failure.status == http.StatusForbidden:
		return a2a.NewError(a2a.ErrUnauthorized, failure.Message)
	case errors.Is(err, store.ErrSessionBusy):
		return a2a.NewError(a2a.ErrUnsupportedOperation, "the context has a task that has not ended")
	case errors.Is(err, store.ErrSessionEnded):
		return a2a.NewError(a2a.ErrUnsupportedOperation, "the context has ended")
	case errors.Is(err, store.ErrAgentDeleted):
		return a2a.NewError(a2a.ErrUnsupportedOperation, "the agent is deleted")
	case errors.Is(err, store.ErrQueueFull):
		return a2a.NewError(a2a.ErrServerError, "too many tasks are queued; retry later")
	}
	return err
}

// SendMessage queues the message as the next turn of its context's session,
// or of a new session if it names no context, and returns the turn's task:
// once the turn has ended, or at once if the request asks for that.
func (h a2aHandler) SendMessage(ctx context.Context, request *a2a.SendMessageRequest) (a2a.SendMessageResult, error) {
	message := request.Message
	switch {
	case message == nil:
		return nil, a2a.NewError(a2a.ErrInvalidParams, "message is required")
	case message.ID == "":
		return nil, a2a.NewError(a2a.ErrInvalidParams, "message.messageId is required")
	case message.TaskID != "":
		if _, err := h.readable(ctx, message.TaskID); err != nil {
			return nil, err
		}
		return nil, a2a.NewError(a2a.ErrUnsupportedOperation, "the task takes no more messages")
	}
	text := textOf(message)
	if text == "" {
		return nil, a2a.NewError(a2a.ErrInvalidParams, "message.parts must have text")
	}
	session, err := h.sessionOf(ctx, message.ContextID)
	if err != nil {
		return nil, err
	}
	turn, err := h.driver.Accept(ctx, session.ID, callerIn(ctx).id, store.Message{ID: message.ID, Text: text})
	if err != nil {
		return nil, refused(err)
	}
	h.queued(ctx, turn)
	config := request.Config
	if config == nil {
		config = &a2a.SendMessageConfig{}
	}
	if !config.ReturnImmediately {
		if turn, err = h.ended(ctx, turn); err != nil {
			return nil, err
		}
	}
	return h.task(ctx, turn, config.HistoryLength)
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
	agent := agentOf(ctx)
	if contextID == "" {
		if !holdsIn(ctx, sessionsRun) {
			return store.Session{}, refused(lacks(sessionsRun))
		}
		session, err := h.store.CreateSession(ctx, agent.ID, callerIn(ctx).id, "", nil)
		return session, refused(err)
	}
	unknown := a2a.NewError(a2a.ErrInvalidParams, "message.contextId is not a context of the agent")
	id, err := uuid.Parse(contextID)
	if err != nil {
		return store.Session{}, unknown
	}
	session, err := h.store.Session(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound), err == nil && session.AgentID != agent.ID:
		return store.Session{}, unknown
	case err != nil:
		return store.Session{}, err
	}
	return session, refused(h.mayWith(ctx, session, uuid.Nil, sends))
}

// ended waits until the turn has ended, and returns it as it is then. It
// returns the turn as it is if the Supervisor stops first.
func (h a2aHandler) ended(ctx context.Context, turn store.Turn) (store.Turn, error) {
	waiting, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-h.closing:
			cancel()
		case <-waiting.Done():
		}
	}()
	after := events.Start
	for turn.EndedAt == nil {
		batch, err := h.events.Read(waiting, turn.ID, after, keepalive)
		stopping := false
		select {
		case <-h.closing:
			stopping = true
		default:
		}
		switch {
		case stopping:
		case err != nil:
			return turn, err
		case len(batch) > 0:
			after = batch[len(batch)-1].ID
			if !events.IsLast(batch[len(batch)-1].Type) {
				continue
			}
		}
		// A turn's record ends before its last event is written, and has
		// ended even if the event log lacks that event.
		if turn, err = h.store.Turn(ctx, turn.ID); err != nil || stopping {
			return turn, err
		}
	}
	return turn, nil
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
	items, err := h.store.TurnItems(ctx, []uuid.UUID{turn.ID})
	if err != nil {
		return nil, err
	}
	task := taskOf(turn, items[turn.ID])
	if history != nil {
		task.History = task.History[max(len(task.History)-max(*history, 0), 0):]
	}
	return task, nil
}

func (h a2aHandler) ListTasks(context.Context, *a2a.ListTasksRequest) (*a2a.ListTasksResponse, error) {
	return nil, a2a.ErrUnsupportedOperation
}

func (h a2aHandler) CancelTask(context.Context, *a2a.CancelTaskRequest) (*a2a.Task, error) {
	return nil, a2a.ErrUnsupportedOperation
}

func (h a2aHandler) SendStreamingMessage(context.Context, *a2a.SendMessageRequest) iter.Seq2[a2a.Event, error] {
	return unsupported
}

func (h a2aHandler) SubscribeToTask(context.Context, *a2a.SubscribeToTaskRequest) iter.Seq2[a2a.Event, error] {
	return unsupported
}

// unsupported is the stream of an operation that the agents do not support.
func unsupported(yield func(a2a.Event, error) bool) {
	yield(nil, a2a.ErrUnsupportedOperation)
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
