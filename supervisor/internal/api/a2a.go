package api

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"log/slog"
	"math"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aext/structuredinput"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

// What every agent supports of the optional features of the Agent2Agent
// (A2A) protocol, and the media types that an agent takes and gives: text,
// and the answer to an approval request as data, which it asks for with
// data.
var (
	a2aCapabilities = a2a.AgentCapabilities{
		Streaming:  true,
		Extensions: []a2a.AgentExtension{structuredinput.NewExtension(structuredinput.DefaultDraft), activitySupport},
	}
	a2aModes = []string{"text/plain", "application/json"}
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
// A2A protocol, /a2a/agents/{agent}: the card below the address, the
// JSON-RPC binding at the address and the HTTP+JSON binding below it. A
// session is a context of the protocol, and a turn is a task.
func (a *api) serveAgents(mux *http.ServeMux) {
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
	alive := a2asrv.WithTransportKeepAlive(keepalive)
	mux.Handle("GET /a2a/agents/{agent}/.well-known/agent-card.json", a.forAgent(handler(a.agentCard)))
	mux.Handle("POST /a2a/agents/{agent}", a.forAgent(a2asrv.NewJSONRPCHandler(served, alive)))
	mux.Handle("/a2a/agents/{agent}/", a.forAgent(a2asrv.NewRESTHandler(served, alive)))
}

// forAgent passes on the requests for the agent that the path names, with
// the agent in the request's context and without the agent's address in the
// request's path. Where callers sign in, the agent is only for the members
// and editors of its space, and administrators. As under /v1, a request's
// body must be JSON and say so.
func (a *api) forAgent(next http.Handler) http.Handler {
	return handler(func(w http.ResponseWriter, r *http.Request) error {
		id, err := pathID(r, "agent")
		if err != nil {
			return err
		}
		agent, err := a.store.Agent(r.Context(), id)
		if err != nil {
			return err
		}
		if err := a.mayIn(r.Context(), agent.Space, memberRole); err != nil {
			return err
		}
		if r.ContentLength != 0 {
			media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || (media != "application/json" && media != "application/a2a+json") {
				return errNotJSON
			}
		}
		r.Body = http.MaxBytesReader(w, r.Body, a.driver.MaxMessageBytes())
		r = r.WithContext(context.WithValue(r.Context(), agentKey{}, agent))
		http.StripPrefix("/a2a/agents/"+r.PathValue("agent"), next).ServeHTTP(w, r)
		return nil
	})
}

// a2aHandler serves the operations of the A2A protocol for the agent of the
// request's context.
type a2aHandler struct {
	*api
}

var _ a2asrv.RequestHandler = a2aHandler{}

// errNoTask is the error for a task that does not exist or is not the
// agent's.
var errNoTask = a2a.NewError(a2a.ErrTaskNotFound, "no such task")

// errNotOwnContext refuses to act in a context to a caller who may only read
// it.
var errNotOwnContext = coded(a2a.ErrUnauthorized, "only the context's owner and administrators may do this", errNotOwner.body.Code)

// errTaskEnded refuses what only a task that has not ended takes.
var errTaskEnded = coded(a2a.ErrUnsupportedOperation, "the task has ended", "turn_ended")

// coded returns the A2A error of the kind for a refusal. The protocol's
// errors are fewer than the refusals, so the error also names its refusal:
// by a code, in the metadata of its ErrorInfo. A refusal that the API under
// /v1 makes too has the code of the API's error.
func coded(kind error, message, code string) *a2a.Error {
	return a2a.NewError(kind, message).WithErrorInfoMeta(map[string]string{"code": code})
}

// refused returns the A2A error for an error of the store that refuses a
// request. Any other error is returned as it is, and the client is told only
// that the request failed.
func refused(err error) error {
	switch {
	case errors.Is(err, store.ErrSessionEnded):
		return coded(a2a.ErrUnsupportedOperation, "the context has ended", errSessionOver.body.Code)
	case errors.Is(err, store.ErrAgentDeleted):
		return coded(a2a.ErrUnsupportedOperation, "the agent is deleted", errAgentGone.body.Code)
	case errors.Is(err, store.ErrQueueFull):
		return coded(a2a.ErrServerError, "too many tasks are queued; retry later", "queue_full")
	case errors.Is(err, store.ErrFileTaken):
		return errNoFile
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
	if again == nil && (request.Config == nil || !request.Config.ReturnImmediately) {
		if turn, err = h.until(ctx, turn, true); err != nil {
			return nil, err
		}
	}
	task, err := h.task(ctx, turn, true, historyLength(request))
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
		if again != nil {
			task, err := h.task(ctx, turn, true, historyLength(request))
			if err == nil {
				task.Status = *again
			}
			yield(task, err)
			return
		}
		h.stream(ctx, turn, historyLength(request), yield)
	}
}

// accept takes the request's message and returns its turn. A message to a
// task answers an approval request for whose answer the task's turn waits:
// if the answer is not taken, accept also returns the status that asks
// again. Any other message is queued as the next turn of its context's
// session, or as the first of a new session if it names no context.
func (h a2aHandler) accept(ctx context.Context, request *a2a.SendMessageRequest) (store.Turn, *a2a.TaskStatus, error) {
	// The token of a person's latest message is kept, sealed: while it
	// lasts, the egress gateway puts it into the requests of the turns that
	// the person sends to the endpoints that take it, and the agents call
	// agents as the person in those turns.
	if who := callerOf(ctx); who.person != nil && who.session == nil && h.secrets.Keys != nil {
		sender := personOf(ctx)
		sealed, err := h.secrets.Keys.Seal(who.person.Token, sender.TokenPlace())
		if err != nil {
			return store.Turn{}, nil, err
		}
		if err := h.events.KeepToken(ctx, sender, sealed, who.person.Expiry); err != nil {
			return store.Turn{}, nil, err
		}
	}
	message := request.Message
	switch {
	case message == nil:
		return store.Turn{}, nil, a2a.NewError(a2a.ErrInvalidParams, "message is required")
	case message.ID == "":
		return store.Turn{}, nil, a2a.NewError(a2a.ErrInvalidParams, "message.messageId is required")
	case message.TaskID != "":
		return h.answer(ctx, message)
	}
	if err := takes(message); err != nil {
		return store.Turn{}, nil, err
	}
	session := uuid.Nil
	var parent *store.Session
	if message.ContextID != "" {
		found, err := h.sessionIn(ctx, message.ContextID)
		if err != nil {
			return store.Turn{}, nil, err
		}
		if found == nil {
			return store.Turn{}, nil, a2a.NewError(a2a.ErrInvalidParams, "message.contextId is not a context of the agent")
		}
		if !h.mayActIn(ctx, *found) {
			return store.Turn{}, nil, errNotOwnContext
		}
		session = found.ID
	} else if calling, fromSandbox := callingSession(ctx); fromSandbox {
		if calling.Depth >= h.driver.MaxAgentDepth() {
			return store.Turn{}, nil, coded(a2a.ErrUnsupportedOperation,
				"the agent is as deep in a chain of agents as the installation allows", "chain_too_deep")
		}
		parent = &calling
	}
	if err := h.acted(ctx, message, session); err != nil {
		return store.Turn{}, nil, err
	}
	files, err := h.filesOf(ctx, message, session)
	if err != nil {
		return store.Turn{}, nil, err
	}
	encoded, err := sentOf(message)
	if err != nil {
		return store.Turn{}, nil, err
	}
	turn, err := h.driver.Accept(ctx, agentOf(ctx).ID, session, encoded, parent, personOf(ctx), h.nameOf(ctx), files...)
	if err != nil {
		return store.Turn{}, nil, refused(err)
	}
	return turn, nil, nil
}

// sentOf returns the message as its sender sent it, as JSON, to keep: without
// its task and context, which are those of its turn and session.
func sentOf(message *a2a.Message) (json.RawMessage, error) {
	sent := *message
	sent.TaskID, sent.ContextID = "", ""
	return json.Marshal(&sent)
}

// takes returns an A2A error for a message without content: no parts, or
// only empty texts. The parts go to the agent's harness as they are.
func takes(message *a2a.Message) error {
	for _, part := range message.Parts {
		if text, isText := part.Content.(a2a.Text); !isText || text != "" {
			return nil
		}
	}
	return a2a.NewError(a2a.ErrInvalidParams, "message has no content")
}

// answer takes the message as the answer to a request for which the turn of
// the message's task waits, and returns the turn: to the request that the
// message names, or else to the oldest. The request is an approval request,
// or a call that waits on a surface. The first answer stands. If the message
// does not answer the request, answer also returns the status that asks
// again.
func (h a2aHandler) answer(ctx context.Context, message *a2a.Message) (store.Turn, *a2a.TaskStatus, error) {
	turn, err := h.turnToAct(ctx, message.TaskID)
	switch {
	case err != nil:
		return store.Turn{}, nil, err
	case message.ContextID != "" && message.ContextID != turn.SessionID.String():
		return store.Turn{}, nil, a2a.NewError(a2a.ErrInvalidParams, "message.contextId is not the context of the task")
	case turn.EndedAt != nil:
		return store.Turn{}, nil, errTaskEnded
	}
	record, _, err := h.events.Record(ctx, turn.ID)
	if err != nil {
		return store.Turn{}, nil, err
	}
	waiting, err := addressed(turn, record, message)
	switch {
	case err != nil:
		return store.Turn{}, nil, err
	case waiting == nil:
		return store.Turn{}, nil, a2a.NewError(a2a.ErrUnsupportedOperation, "the task waits for no answer")
	}
	task := &a2a.Task{ID: a2a.TaskID(turn.ID.String()), ContextID: turn.SessionID.String()}
	by := events.PersonOf(personOf(ctx), h.nameOf(ctx))
	if waiting.surface != "" {
		reply, again, err := waiting.heard(task, message)
		if err != nil || again != nil {
			return turn, again, err
		}
		sent, err := sentOf(message)
		if err != nil {
			return store.Turn{}, nil, err
		}
		return turn, nil, h.events.Reply(ctx, turn.ID, waiting.ID, reply, sent, by)
	}
	option, again, err := waiting.chosen(ctx, task, message)
	if err != nil || again != nil {
		return turn, again, err
	}
	sent, err := sentOf(message)
	if err != nil {
		return store.Turn{}, nil, err
	}
	if err := h.events.Answer(ctx, turn.ID, waiting.ID, option, sent, by); err != nil {
		return store.Turn{}, nil, err
	}
	return turn, nil, nil
}

// addressed returns the request that the message answers, of those that
// wait: the one with the ID of the message's structured input, or the call
// that waits on the surface of the message's A2UI action, or else the
// oldest. A message that names a request which does not wait is for the
// oldest, which refuses it. addressed returns nil if no request waits.
func addressed(turn store.Turn, record *turnrecord.Record, message *a2a.Message) (*asked, error) {
	requests := waitingIn(record)
	for _, part := range message.Parts {
		input, tagged := structuredinput.GetPartMetadata(part)
		if !tagged || input.Type != structuredinput.PartTypeStructuredInput || input.ID == "" {
			continue
		}
		if at := slices.IndexFunc(requests, func(request turnrecord.Request) bool { return request.ID == input.ID }); at >= 0 {
			return askingFor(requests[at], waitedSince(turn))
		}
		break
	}
	for _, action := range actionsIn(message) {
		surface, _ := action["surfaceId"].(string)
		if at := slices.IndexFunc(requests, func(request turnrecord.Request) bool { return request.Surface == surface }); surface != "" && at >= 0 {
			return askingFor(requests[at], waitedSince(turn))
		}
	}
	if len(requests) == 0 {
		return nil, nil
	}
	return askingFor(requests[0], waitedSince(turn))
}

// sessionIn returns the session that the context ID names, if it names a
// session of the agent, or nil. Whoever may call the agent reads its
// sessions.
func (h a2aHandler) sessionIn(ctx context.Context, contextID string) (*store.Session, error) {
	id, err := uuid.Parse(contextID)
	if err != nil {
		return nil, nil
	}
	session, err := h.store.Session(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound), err == nil && session.AgentID != agentOf(ctx).ID:
		return nil, nil
	case err != nil:
		return nil, err
	}
	return &session, nil
}

// turnOf returns the turn of the task, if it is a turn of the agent, and the
// turn's session.
func (h a2aHandler) turnOf(ctx context.Context, task a2a.TaskID) (store.Turn, store.Session, error) {
	id, err := uuid.Parse(string(task))
	if err != nil {
		return store.Turn{}, store.Session{}, errNoTask
	}
	turn, err := h.store.Turn(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.Turn{}, store.Session{}, errNoTask
	}
	if err != nil {
		return store.Turn{}, store.Session{}, err
	}
	session, err := h.sessionIn(ctx, turn.SessionID.String())
	switch {
	case err != nil:
		return store.Turn{}, store.Session{}, err
	case session == nil:
		return store.Turn{}, store.Session{}, errNoTask
	}
	return turn, *session, nil
}

// turnToAct returns the turn of the task, as turnOf does, if the caller may
// act in the turn's session.
func (h a2aHandler) turnToAct(ctx context.Context, task a2a.TaskID) (store.Turn, error) {
	turn, session, err := h.turnOf(ctx, task)
	if err == nil && !h.mayActIn(ctx, session) {
		return store.Turn{}, errNotOwnContext
	}
	return turn, err
}

// untilStopping returns a context that is done when ctx is, or when the
// Supervisor stops.
func (a *api) untilStopping(ctx context.Context) (context.Context, context.CancelFunc) {
	waiting, cancel := context.WithCancel(ctx)
	go func() {
		select {
		case <-a.closing:
			cancel()
		case <-waiting.Done():
		}
	}()
	return waiting, cancel
}

func (h a2aHandler) stopping() bool {
	select {
	case <-h.closing:
		return true
	default:
		return false
	}
}

// read returns the turn's events after the position after, oldest first,
// waiting up to keepalive for the first. Events that ask a person are read
// with all the events that follow them by then, so that a request whose
// answer is there is seen with it.
func (h a2aHandler) read(ctx context.Context, turnID uuid.UUID, after string) ([]events.Event, error) {
	batch, err := h.events.Read(ctx, turnID, after, keepalive)
	if err != nil || !slices.ContainsFunc(batch, requesting) {
		return batch, err
	}
	for {
		more, err := h.events.Read(ctx, turnID, batch[len(batch)-1].ID, 0)
		if err != nil || len(more) == 0 {
			return batch, err
		}
		batch = append(batch, more...)
	}
}

// add adds the event to the turn's record. An event that cannot be read is
// skipped, so that the rest of the turn can still be read.
func add(ctx context.Context, record *turnrecord.Record, turnID uuid.UUID, event events.Event) turnrecord.Delta {
	delta, err := event.Apply(record)
	if err != nil {
		slog.WarnContext(ctx, "skip invalid turn event", "turn", turnID, "event", event.ID, "error", err)
	}
	return delta
}

// until waits until the turn has ended, or, if asks, until it waits for the
// answer to an approval request, and returns the turn as it is then. It
// returns the turn as it is if the Supervisor stops first.
func (h a2aHandler) until(ctx context.Context, turn store.Turn, asks bool) (store.Turn, error) {
	waiting, cancel := h.untilStopping(ctx)
	defer cancel()
	record := turnrecord.New()
	after := events.Start
	for turn.EndedAt == nil {
		batch, err := h.read(waiting, turn.ID, after)
		stopping := h.stopping()
		if err != nil && !stopping {
			return turn, err
		}
		// Nothing more follows a turn's last event, and a silent turn may
		// have ended without one.
		over := stopping || len(batch) == 0
		for _, event := range batch {
			after = event.ID
			if event.Type == events.TurnRewound {
				record = turnrecord.New()
			}
			over = over || events.IsLast(event.Type)
			add(ctx, record, turn.ID, event)
		}
		asked := asks && len(waitingIn(record)) > 0
		if !over && !asked {
			continue
		}
		// A turn ends in the store before its last event is written, and has
		// ended even if the event log lacks that event.
		if turn, err = h.store.Turn(ctx, turn.ID); err != nil || stopping || asked {
			return turn, err
		}
	}
	return turn, nil
}

// stream sends the turn's task as it is, with no more than historyLength of
// the messages of its history, and then what happens in the turn until it
// has ended or waits for a person: the task's status as it changes, and what
// the agent says as chunks of the response artifact, which a client appends
// to what the task has. A caller of the activity extension also gets
// each event of the turn that clients are told: with the event of the stream
// that tells it, or else with one that repeats the task's status. The stream
// ends early if the Supervisor stops.
func (h a2aHandler) stream(ctx context.Context, turn store.Turn, historyLength *int, yield func(a2a.Event, error) bool) {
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
	items, err := itemsOf(ctx, h.store, turn, record)
	if err != nil {
		yield(nil, err)
		return
	}
	message, err := h.messageOf(ctx, turn, historyLength)
	if err != nil {
		yield(nil, err)
		return
	}
	names, err := h.namesOf(ctx, turn)
	if err != nil {
		yield(nil, err)
		return
	}
	task, err := taskOf(ctx, turn, names, items, record, message, true)
	if err != nil {
		yield(nil, err)
		return
	}
	if !yield(trimmed(task, historyLength), nil) || turn.EndedAt != nil || task.Status.State == a2a.TaskStateInputRequired {
		return
	}
	said := len(task.Artifacts) > 0

	waiting, cancel := h.untilStopping(ctx)
	defer cancel()
	for {
		batch, err := h.read(waiting, turn.ID, after)
		if waiting.Err() != nil {
			// The client is gone, or it subscribes to the task again, at a
			// Supervisor that does not stop.
			return
		}
		if err != nil {
			yield(nil, err)
			return
		}
		over := len(batch) == 0
		answered := answeredIn(batch)
		// held is the first request of the batch that waits for a person:
		// the status that asks for it tells it.
		var held *events.Event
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
			case event.Type == events.ApprovalAnswered, event.Type == events.SurfaceReplied:
				add(ctx, record, turn.ID, event)
				continue
			case event.Type == events.TurnRewound:
				// What the agent said follows again, and replaces what the
				// task has.
				record, said = turnrecord.New(), false
			case event.Type == events.TurnStarted:
				started, err := h.store.Turn(ctx, turn.ID)
				if err != nil {
					yield(nil, err)
					return
				}
				// The turn may have ended by now. Its status here is that of
				// when it ran, and its last one ends the stream.
				started.State, started.EndedAt = store.TurnRunning, nil
				turn = started
				told = statusEvent(turn, task, nil)
			case event.Type == turnrecord.SurfaceUpdate:
				add(ctx, record, turn.ID, event)
				// The agent drew on a surface: a message of the task, which
				// goes on working.
				var update struct {
					Message json.RawMessage `json:"message"`
				}
				// The record has read the event.
				_ = json.Unmarshal([]byte(event.Data), &update)
				shown := statusEvent(turn, task, nil)
				shown.Status.Message = drawn(turn, task, "event "+event.ID, []json.RawMessage{update.Message})
				told = shown
			case requesting(event) && !answered[requestOf(event)]:
				add(ctx, record, turn.ID, event)
				if held == nil {
					held = &event
				}
				continue
			default:
				delta := add(ctx, record, turn.ID, event)
				begins = delta.Begins
				var piece *a2a.Part
				switch {
				case delta.Thought:
				case delta.Block != nil:
					piece = partOf(delta.Block)
				case delta.Text != "":
					if delta.Begins && said {
						delta.Text = "\n\n" + delta.Text
					}
					piece = a2a.NewTextPart(delta.Text)
				}
				if piece != nil {
					chunk := a2a.NewArtifactUpdateEvent(task, responseArtifact, piece)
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
		if over {
			// A turn ends in the store before its last event is written, and
			// has ended even if the event log lacks that event.
			ended, err := h.store.Turn(ctx, turn.ID)
			if err != nil {
				yield(nil, err)
				return
			}
			if ended.EndedAt != nil {
				var last a2a.Event = statusEvent(ended, task, nil)
				if activity {
					names, err := h.namesOf(ctx, ended)
					if err != nil {
						yield(nil, err)
						return
					}
					eventType, data := lastOf(ended, names.canceller)
					last = telling(last, eventType, data, false)
				}
				yield(last, nil)
				return
			}
		}
		if requests := waitingIn(record); len(requests) > 0 {
			// The stream of a task ends where the task waits for a person.
			request, err := askingFor(requests[0], waitedSince(turn))
			if err != nil {
				yield(nil, err)
				return
			}
			var asks a2a.Event = statusEvent(turn, task, request)
			if activity && held != nil {
				asks = telling(asks, held.Type, held.Data, false)
			}
			yield(asks, nil)
			return
		}
	}
}

// requesting reports whether the event is a request for a person: an
// approval request, or a call that waits on a surface.
func requesting(event events.Event) bool {
	return event.Type == turnrecord.ApprovalRequested || event.Type == turnrecord.SurfaceWaiting
}

// answeredIn returns the IDs of the requests that the events answer or
// resolve.
func answeredIn(batch []events.Event) map[string]bool {
	answered := map[string]bool{}
	for _, event := range batch {
		switch event.Type {
		case events.ApprovalAnswered, turnrecord.ApprovalResolved, events.SurfaceReplied, turnrecord.SurfaceAnswered, turnrecord.SurfaceCancelled:
			answered[requestOf(event)] = true
		}
	}
	return answered
}

// requestOf returns the ID of the request that an event of one is about:
// the id of an approval request's events, and the request of the others.
func requestOf(event events.Event) string {
	var request struct {
		ID      string `json:"id"`
		Request string `json:"request"`
	}
	// An event that cannot be read is about no request.
	_ = json.Unmarshal([]byte(event.Data), &request)
	switch event.Type {
	case turnrecord.ApprovalRequested, events.ApprovalAnswered, turnrecord.ApprovalResolved:
		return request.ID
	}
	return request.Request
}

// GetTask returns the task of a turn of the agent.
func (h a2aHandler) GetTask(ctx context.Context, request *a2a.GetTaskRequest) (*a2a.Task, error) {
	turn, _, err := h.turnOf(ctx, request.ID)
	if err != nil {
		return nil, err
	}
	return h.task(ctx, turn, true, request.HistoryLength)
}

// ListTasks lists the tasks of a context, the turns of its session, newest
// first and a page at a time: all of them, or those in a state or with a
// status after a time. A context that is not the agent's has none.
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
	session, err := h.sessionIn(ctx, request.ContextID)
	if err != nil || session == nil {
		return listed, err
	}

	// A turn can finish after a later message was queued. Sequence
	// numbers order the page, but cannot bound a status time filter.
	filtered := request.Status != a2a.TaskStateUnspecified || request.StatusTimestampAfter != nil
	before, batch := cursor, size+1
	if filtered {
		// TotalSize includes matches on both sides of the cursor.
		before, batch = math.MaxInt32, maxListedTasks
	} else {
		last, err := h.store.LastTurns(ctx, []uuid.UUID{session.ID})
		if err != nil {
			return nil, err
		}
		listed.TotalSize = last[session.ID].Seq
	}
	var lastSeq int
	for {
		turns, err := h.store.TurnsSince(ctx, session.ID, before, batch, request.StatusTimestampAfter)
		if err != nil {
			return nil, err
		}
		for _, turn := range turns {
			before = turn.Seq
			var task *a2a.Task
			if filtered && turn.State == store.TurnRunning {
				// Only a running turn can be waiting for input. Read its
				// status once for both the filter and the page.
				task, err = h.task(ctx, turn, request.IncludeArtifacts, request.HistoryLength)
				if err != nil {
					return nil, err
				}
			}
			if filtered {
				if !matchesTask(request, turn, task) {
					continue
				}
				listed.TotalSize++
			}
			if turn.Seq >= cursor || listed.NextPageToken != "" {
				continue
			}
			if len(listed.Tasks) == size {
				listed.NextPageToken = strconv.Itoa(lastSeq)
				continue
			}
			if task == nil {
				task, err = h.task(ctx, turn, request.IncludeArtifacts, request.HistoryLength)
				if err != nil {
					return nil, err
				}
			}
			listed.Tasks = append(listed.Tasks, task)
			lastSeq = turn.Seq
		}
		if !filtered || len(turns) < batch {
			return listed, nil
		}
	}
}

func matchesTask(request *a2a.ListTasksRequest, turn store.Turn, running *a2a.Task) bool {
	state, at := stateOf(turn), since(turn)
	if running != nil {
		state, at = running.Status.State, *running.Status.Timestamp
	}
	return (request.Status == a2a.TaskStateUnspecified || state == request.Status) &&
		(request.StatusTimestampAfter == nil || at.After(*request.StatusTimestampAfter))
}

// CancelTask cancels the turn of a task, and returns the task: once the turn
// has ended, if it runs. Cancelling a cancelled task returns it as it is.
func (h a2aHandler) CancelTask(ctx context.Context, request *a2a.CancelTaskRequest) (*a2a.Task, error) {
	turn, err := h.turnToAct(ctx, request.ID)
	if err != nil {
		return nil, err
	}
	if turn, err = h.driver.Cancel(ctx, turn.ID, personOf(ctx), h.nameOf(ctx)); err != nil {
		return nil, err
	}
	switch {
	case turn.EndedAt == nil:
		if turn, err = h.until(ctx, turn, false); err != nil {
			return nil, err
		}
	case turn.State != store.TurnCancelled:
		return nil, coded(a2a.ErrTaskNotCancelable, "the task has ended", "turn_ended")
	}
	return h.task(ctx, turn, true, nil)
}

// SubscribeToTask streams the task of a turn that has not ended, and what
// happens in the turn until it has.
func (h a2aHandler) SubscribeToTask(ctx context.Context, request *a2a.SubscribeToTaskRequest) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		turn, _, err := h.turnOf(ctx, request.ID)
		switch {
		case err != nil:
			yield(nil, err)
		case turn.EndedAt != nil:
			yield(nil, errTaskEnded)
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
	return nil, a2a.ErrExtendedCardNotConfigured
}

// waitedSince returns since when the turn has waited for a person, by the
// millisecond, as a status tells it.
func waitedSince(turn store.Turn) time.Time {
	if turn.WaitingSince != nil {
		return turn.WaitingSince.Truncate(time.Millisecond)
	}
	return since(turn)
}
