package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"iter"
	"math"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aext/structuredinput"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/google/uuid"

	v1 "aviary/api/v1"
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
	responses := a.responses
	const fields = "GET /a2a/agents/{agent}/sessions/{session}/turns/{turn}/"
	mux.Handle(fields+"bodies/{body}", a.forAgent(handler(a.readTurnBody)))
	mux.Handle(fields+"messages", a.forAgent(handler(a.readMessages)))
	mux.Handle("GET /a2a/agents/{agent}/.well-known/agent-card.json", a.forAgent(handler(a.agentCard)))
	mux.Handle("POST /a2a/agents/{agent}", a.forAgent(responses.wrap(a2asrv.NewJSONRPCHandler(served, alive))))
	mux.Handle("/a2a/agents/{agent}/", a.forAgent(responses.wrap(a2asrv.NewRESTHandler(served, alive))))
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
		release, err := a.store.Request(r.Context(), personOf(r.Context()), r.Method == http.MethodPost)
		if err != nil {
			return err
		}
		agent, err := a.store.Agent(r.Context(), id)
		if err == nil {
			err = a.mayIn(r.Context(), agent.Space, memberRole)
		}
		release()
		if err != nil {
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

var errNotOwnContext = coded(a2a.ErrUnauthorized, "only the context's owner may send messages or answers", errNotOwner.body.Code)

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
	case errors.Is(err, store.ErrNotOwner):
		return errNotOwnContext
	case errors.Is(err, store.ErrSessionEnded):
		return coded(a2a.ErrUnsupportedOperation, "the context has ended", errSessionOver.body.Code)
	case errors.Is(err, store.ErrAgentDeleted):
		return coded(a2a.ErrUnsupportedOperation, "the agent is deleted", errAgentGone.body.Code)
	case errors.Is(err, store.ErrStorageFull):
		return coded(a2a.ErrServerError, errStorageFull.body.Message, errStorageFull.body.Code)
	case errors.Is(err, store.ErrStorageRate):
		return coded(a2a.ErrServerError, errStorageRate.body.Message, errStorageRate.body.Code)
	case errors.Is(err, store.ErrQueueFull):
		return coded(a2a.ErrServerError, "too many tasks are queued; retry later", "queue_full")
	case errors.Is(err, store.ErrSenderQueueFull):
		return coded(a2a.ErrServerError, "you have too many tasks queued; retry later", "sender_queue_full")
	case errors.Is(err, store.ErrDelegation):
		return coded(a2a.ErrServerError, store.ErrDelegation.Error(), "delegation_limit")
	case errors.Is(err, store.ErrWorkerLimit):
		return coded(a2a.ErrServerError, "the calling agent cannot wait for this task within the sender's worker limit", "sender_worker_full")
	case errors.Is(err, store.ErrFileTaken):
		return errNoFile
	}
	return err
}

// SendMessage returns the task immediately on request, otherwise on
// input, quarantine or completion.
func (h a2aHandler) SendMessage(ctx context.Context, request *a2a.SendMessageRequest) (a2a.SendMessageResult, error) {
	wait := request.Config == nil || !request.Config.ReturnImmediately
	turn, again, err := h.accept(ctx, request, wait)
	if err != nil {
		return nil, err
	}
	wait = wait && again == nil
	if err := h.reserveReply(ctx, turn.ID, wait); err != nil {
		return nil, err
	}
	if wait {
		if turn, err = h.until(ctx, turn, true); err != nil {
			return nil, err
		}
	}
	task, _, err := h.snapshot(ctx, turn, historyLength(request))
	if err == nil {
		retryStatus(task, again)
	}
	return task, err
}

// Another client may have answered or cancelled before the refresh.
func retryStatus(task *a2a.Task, again *a2a.TaskStatus) {
	if again != nil && again.Message != nil && task.Status.State == a2a.TaskStateInputRequired && task.Status.Message != nil && task.Status.Message.ID == again.Message.ID {
		// Keep the snapshot's drawing or file links when adding a diagnostic.
		for _, part := range task.Status.Message.Parts {
			if _, linked := part.Content.(a2a.URL); linked || part.MediaType == a2uiType {
				if len(again.Message.Parts) > 0 {
					why, _, _ := strings.Cut(again.Message.Parts[0].Text(), ". ")
					task.Status.Message.Parts = append([]*a2a.Part{a2a.NewTextPart(why + ". ")}, task.Status.Message.Parts...)
				}
				return
			}
		}
		task.Status.Message = again.Message
	}
}

// SendStreamingMessage takes the message as accept does, and streams the
// turn's task and what happens in the turn until it has ended or waits for
// the answer to an approval request.
func (h a2aHandler) SendStreamingMessage(ctx context.Context, request *a2a.SendMessageRequest) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		turn, again, err := h.accept(ctx, request, false)
		if err != nil {
			yield(nil, err)
			return
		}
		if err := h.reserveReply(ctx, turn.ID, again == nil); err != nil {
			yield(nil, err)
			return
		}
		h.stream(ctx, turn, historyLength(request), again, yield)
	}
}

// accept takes the request's message and returns its turn. A message to a
// task answers an approval request for whose answer the task's turn waits:
// if the answer is not taken, accept also returns the status that asks
// again. Any other message is queued as the next turn of its context's
// session, or as the first of a new session if it names no context.
func (h a2aHandler) accept(ctx context.Context, request *a2a.SendMessageRequest, wait bool) (store.Turn, *a2a.TaskStatus, error) {
	defer finishBody(ctx)
	message := request.Message
	switch {
	case message == nil:
		return store.Turn{}, nil, a2a.NewError(a2a.ErrInvalidParams, "message is required")
	case message.ID == "":
		return store.Turn{}, nil, a2a.NewError(a2a.ErrInvalidParams, "message.messageId is required")
	case len(message.ID) > 256:
		return store.Turn{}, nil, a2a.NewError(a2a.ErrInvalidParams, "message.messageId must be at most 256 bytes")
	}
	if message.TaskID != "" {
		if _, err := uuid.Parse(string(message.TaskID)); err != nil {
			return store.Turn{}, nil, errNoTask
		}
	}
	release, err := h.request(ctx, message.TaskID != "")
	if err != nil {
		return store.Turn{}, nil, err
	}
	defer release()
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
	if message.TaskID != "" {
		return h.answer(ctx, message)
	}
	if err := takes(message); err != nil {
		return store.Turn{}, nil, err
	}
	session := uuid.Nil
	var parentSession *store.Session
	calling, fromSandbox := callingSession(ctx)
	if message.ContextID != "" {
		found, err := h.sessionIn(ctx, message.ContextID)
		if err != nil {
			return store.Turn{}, nil, err
		}
		if found == nil {
			return store.Turn{}, nil, a2a.NewError(a2a.ErrInvalidParams, "message.contextId is not a context of the agent")
		}
		if !h.owns(ctx, *found) {
			return store.Turn{}, nil, errNotOwnContext
		}
		session = found.ID
	} else if fromSandbox {
		if calling.Depth >= h.driver.MaxAgentDepth() {
			return store.Turn{}, nil, coded(a2a.ErrUnsupportedOperation,
				"the agent is as deep in a chain of agents as the installation allows", "chain_too_deep")
		}
		parentSession = &calling
	}
	if err := h.acted(ctx, message, session); err != nil {
		return store.Turn{}, nil, err
	}
	// A missing context is a request to open a session. Keep it distinct
	// from the ID of the session that the server assigns.
	sender := personOf(ctx)
	agent := agentOf(ctx).ID
	scope, _ := json.Marshal([]string{sender.Issuer, sender.Subject, agent.String(), calling.ID.String(), session.String(), message.ID})
	key := sha256.Sum256(scope)
	in := store.Submission{
		AgentID: agent, SessionID: session, ParentSession: parentSession, Title: titleOf(message),
		Delegation: callerOf(ctx).delegation, Sender: sender, Name: h.nameOf(ctx), Key: key[:],
	}
	turn, err := h.submit(ctx, &in, message, wait && fromSandbox, calling.ID)
	// A retry can reach a limit or find an upload already claimed
	// before the transaction gets to the unique key.
	switch err {
	case store.ErrSubmitted, store.ErrDelegation, errNoFile, store.ErrSessionEnded, store.ErrStorageRate, store.ErrStorageFull, store.ErrWorkerLimit:
		turn, err = h.previousSubmission(ctx, in, message, err)
	}
	if err != nil {
		h.driver.Refused(err)
	}
	return turn, nil, refused(err)
}

func (h a2aHandler) submit(ctx context.Context, in *store.Submission, message *a2a.Message, blocking bool, caller uuid.UUID) (store.Turn, error) {
	// Even without a unique parent, a retry can find an existing task
	// and wait for it. Check the caller's place before taking that path.
	if blocking {
		if err := h.driver.CheckDelegation(ctx, in.Sender, caller, in.SessionID); err != nil {
			return store.Turn{}, err
		}
	}
	if caller != uuid.Nil && in.Delegation.Parent == uuid.Nil {
		return store.Turn{}, store.ErrDelegation
	}
	var err error
	in.Files, err = h.filesOf(ctx, message, in.SessionID)
	if err != nil {
		return store.Turn{}, err
	}
	in.Message, err = sentOf(message)
	if err != nil {
		return store.Turn{}, err
	}
	return h.driver.Accept(ctx, *in)
}

func (h a2aHandler) previousSubmission(ctx context.Context, in store.Submission, message *a2a.Message, refusal error) (store.Turn, error) {
	id, err := h.store.SubmittedTurn(ctx, in.Key)
	if errors.Is(err, store.ErrNotFound) {
		if errors.Is(refusal, store.ErrSubmitted) {
			return store.Turn{}, errNoTask
		}
		return store.Turn{}, refusal
	}
	if err != nil {
		return store.Turn{}, err
	}
	turn, err := h.ownedTurn(ctx, a2a.TaskID(id.String()))
	if err != nil {
		return store.Turn{}, err
	}
	// The first send may have claimed the upload for a new session.
	if in.Message == nil {
		if _, err := h.filesOf(ctx, message, turn.SessionID); err != nil {
			return store.Turn{}, err
		}
		in.Message, err = sentOf(message)
		if err != nil {
			return store.Turn{}, err
		}
	}
	same, err := h.store.SameMessage(ctx, id, in.Message)
	if err != nil {
		return store.Turn{}, err
	}
	if !same {
		return store.Turn{}, coded(a2a.ErrInvalidParams, "messageId already identifies a different message", "message_id_conflict")
	}
	// Even a retry must not block a worker needed by the task it found.
	if refusal == store.ErrWorkerLimit && turn.EndedAt == nil {
		return store.Turn{}, busyTask(id)
	}
	return turn, nil
}

// sentOf returns the message as its sender sent it, as JSON, to keep: without
// its task and context, which are those of its turn and session.
func sentOf(message *a2a.Message) (json.RawMessage, error) {
	sent := *message
	sent.TaskID, sent.ContextID = "", ""
	return json.Marshal(&sent)
}

// titleOf returns the title of a session that the message opens: the first
// line of its text, or else the name of its first file, or else its first
// part as JSON.
func titleOf(message *a2a.Message) string {
	for _, part := range message.Parts {
		if title := firstLine(part.Text()); title != "" {
			return title
		}
	}
	for _, part := range message.Parts {
		if title := firstLine(part.Filename); title != "" {
			return title
		}
	}
	sent, _ := json.Marshal(message.Parts[0])
	return firstLine(string(sent))
}

// firstLine returns the first line of the text that is not blank, without
// control characters and cut to maxTitle characters.
func firstLine(text string) string {
	for line := range strings.Lines(text) {
		var title []rune
		for _, r := range strings.TrimSpace(line) {
			if len(title) == maxTitle {
				break
			}
			if unicode.IsSpace(r) {
				r = ' '
			}
			if !unicode.IsControl(r) {
				title = append(title, r)
			}
		}
		if len(title) > 0 {
			return string(title)
		}
	}
	return ""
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

func (h a2aHandler) answerTurn(ctx context.Context, message *a2a.Message) (store.Turn, error) {
	turn, err := h.ownedTurn(ctx, message.TaskID)
	switch {
	case err != nil:
		return store.Turn{}, err
	case message.ContextID != "" && message.ContextID != turn.SessionID.String():
		return store.Turn{}, a2a.NewError(a2a.ErrInvalidParams, "message.contextId is not the context of the task")
	case turn.EndedAt != nil:
		return store.Turn{}, errTaskEnded
	}
	return turn, nil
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
	turn, session, err := h.store.AgentTurn(ctx, agentOf(ctx).ID, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.Turn{}, store.Session{}, errNoTask
	}
	return turn, session, err
}

func (h a2aHandler) ownedTurn(ctx context.Context, task a2a.TaskID) (store.Turn, error) {
	turn, session, err := h.turnOf(ctx, task)
	if err == nil && !h.owns(ctx, session) {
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

func responseChunk(task *a2a.Task, base string, delta turnrecord.Delta, bodies []v1.Body, said *bool) a2a.Event {
	var pieces []*a2a.Part
	switch {
	case delta.Thought:
	case delta.Block != nil:
		pieces = blockIn(base, 0, delta.Block, bodies, "/content")
	case delta.Text != "":
		if delta.Begins && *said {
			delta.Text = "\n\n" + delta.Text
		}
		pieces = append(pieces, a2a.NewTextPart(delta.Text))
	}
	if pieces != nil {
		chunk := a2a.NewArtifactUpdateEvent(task, responseArtifact, pieces...)
		chunk.Artifact.Name, chunk.Append = responseArtifact, *said
		*said = true
		return chunk
	}
	return nil
}

// requesting reports whether the event is a request for a person: an
// approval request, or a call that waits on a surface.
func requesting(event events.Event) bool {
	return event.Type == turnrecord.ApprovalRequested || event.Type == turnrecord.SurfaceWaiting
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
	case turnrecord.ApprovalRequested, turnrecord.ApprovalResolved:
		return request.ID
	}
	return request.Request
}

// GetTask returns the task of a turn of the agent.
func (h a2aHandler) GetTask(ctx context.Context, request *a2a.GetTaskRequest) (*a2a.Task, error) {
	id, err := uuid.Parse(string(request.ID))
	if err != nil {
		return nil, errNoTask
	}
	release, err := h.request(ctx, false)
	if err != nil {
		return nil, err
	}
	session, seq, err := h.store.TurnPosition(ctx, agentOf(ctx).ID, id)
	release()
	if errors.Is(err, store.ErrNotFound) {
		return nil, errNoTask
	}
	if err != nil {
		return nil, err
	}
	task, _, err := h.snapshot(ctx, store.Turn{ID: id, SessionID: session, Seq: seq}, request.HistoryLength)
	return task, err
}

// ListTasks uses the status timestamp shown to clients. Each page is
// scoped to the authorized agent, even when no context was requested.
func (h a2aHandler) ListTasks(ctx context.Context, request *a2a.ListTasksRequest) (*a2a.ListTasksResponse, error) {
	size := request.PageSize
	if size == 0 {
		size = defaultListedTasks
	} else if size < 1 || size > maxListedTasks {
		return nil, a2a.NewError(a2a.ErrInvalidParams, "pageSize must be between 1 and 100")
	}
	listed := &a2a.ListTasksResponse{Tasks: []*a2a.Task{}, PageSize: size}
	var session uuid.UUID
	if request.ContextID != "" {
		id, err := uuid.Parse(request.ContextID)
		if err != nil || id == uuid.Nil {
			return listed, nil
		}
		session = id
	}
	filter := &store.TaskList{AgentID: agentOf(ctx).ID}
	if request.PageToken != "" {
		before, err := taskCursor(request.PageToken, session)
		if err != nil {
			return nil, err
		}
		filter.Before = before
	}
	if request.Status != a2a.TaskStateUnspecified {
		for state, status := range taskStates {
			if status == request.Status {
				filter.States = append(filter.States, state)
			}
		}
		if len(filter.States) == 0 {
			return listed, nil
		}
	}
	if after := request.StatusTimestampAfter; after != nil {
		// Round the inclusive lower bound up before PostgreSQL rounds
		// the request to microseconds.
		since := after.Truncate(time.Millisecond)
		if since.Before(*after) {
			since = since.Add(time.Millisecond)
		}
		filter.Since = &since
	}
	query := store.HistoryQuery{Limit: size, Tasks: filter}
	page, err := h.taskHistory(ctx, session, query, request.IncludeArtifacts, request.HistoryLength)
	if err != nil {
		return nil, err
	}
	listed.TotalSize = page.Total
	for _, turn := range page.Turns {
		task, err := page.task(ctx, page.view(turn), request.IncludeArtifacts, request.HistoryLength)
		if err != nil {
			return nil, err
		}
		listed.Tasks = append(listed.Tasks, task)
	}
	if page.More {
		last := page.Turns[len(page.Turns)-1]
		at := listed.Tasks[len(listed.Tasks)-1].Status.Timestamp
		data, err := json.Marshal(store.TaskCursor{At: at.UTC(), Session: last.SessionID, Seq: last.Seq})
		if err != nil {
			return nil, err
		}
		listed.NextPageToken = base64.RawURLEncoding.EncodeToString(data)
	}
	return listed, nil
}

func taskCursor(token string, session uuid.UUID) (*store.TaskCursor, error) {
	invalid := a2a.NewError(a2a.ErrInvalidParams, "pageToken is not the token of a page")
	if len(token) > 192 {
		return nil, invalid
	}
	var c store.TaskCursor
	data, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || json.Unmarshal(data, &c) != nil || c.Seq < 1 || c.Seq > math.MaxInt32 ||
		c.At.IsZero() || c.At.Nanosecond()%int(time.Millisecond) != 0 || c.Session == uuid.Nil ||
		(session != uuid.Nil && session != c.Session) {
		return nil, invalid
	}
	return &c, nil
}

// The operation may already have taken effect. Never report request_busy
// after accepting a message, answer or cancellation.
func busyTask(id uuid.UUID) error {
	return a2a.NewError(a2a.ErrServerError, "response busy, read task "+id.String()+" with GetTask").
		WithErrorInfoMeta(map[string]string{"code": "task_response_busy", "taskId": id.String()})
}

// A single task uses the same budget and snapshot as a one-turn page.
// Its view also identifies the exact position at which a stream resumes.
func (h a2aHandler) snapshot(ctx context.Context, turn store.Turn, history *int) (*a2a.Task, *turnView, error) {
	query := store.HistoryQuery{Before: turn.Seq + 1, Limit: 1}
	page, err := h.taskHistory(ctx, turn.SessionID, query, true, history)
	if errors.Is(err, errTaskBusy) {
		return nil, nil, busyTask(turn.ID)
	}
	if err != nil {
		return nil, nil, err
	}
	if len(page.Turns) == 0 || page.Turns[0].ID != turn.ID {
		return nil, nil, errNoTask
	}
	view := page.view(page.Turns[0])
	task, err := page.task(ctx, view, true, history)
	return task, view, err
}

func (h a2aHandler) taskHistory(ctx context.Context, session uuid.UUID, query store.HistoryQuery, artifacts bool, history *int) (historyPage, error) {
	query.Messages = history == nil || *history > 0
	query.Items = query.Messages || artifacts
	query.Details = tellsActivity(ctx)
	return h.history(ctx, session, query)
}

func (page historyPage) task(ctx context.Context, view *turnView, artifacts bool, history *int) (*a2a.Task, error) {
	card := view.card
	message, err := addressedFiles(ctx, card.Message)
	if err != nil {
		return nil, err
	}
	names := named{sender: card.SenderName, canceller: card.CancellerName}
	return taskOf(ctx, view, names, message, artifacts, history)
}

// CancelTask may return a working task if the stop could not be confirmed.
func (h a2aHandler) CancelTask(ctx context.Context, request *a2a.CancelTaskRequest) (*a2a.Task, error) {
	if _, err := uuid.Parse(string(request.ID)); err != nil {
		return nil, errNoTask
	}
	release, err := h.request(ctx, true)
	if err != nil {
		return nil, err
	}
	turn, session, err := h.turnOf(ctx, request.ID)
	if err == nil && !h.mayManage(ctx, session) {
		err = coded(a2a.ErrUnauthorized, "only the owner or an administrator may cancel a task", errForbidden.body.Code)
	}
	if err == nil && turn.EndedAt == nil {
		turn, err = h.driver.Cancel(ctx, turn.ID, personOf(ctx), h.nameOf(ctx))
	}
	release()
	if err != nil {
		return nil, err
	}
	if turn.EndedAt != nil && turn.State != store.TurnCancelled {
		return nil, coded(a2a.ErrTaskNotCancelable, "the task has ended", "turn_ended")
	}
	if err := h.reserveReply(ctx, turn.ID, turn.EndedAt == nil); err != nil {
		return nil, err
	}
	if turn.EndedAt == nil {
		if turn, err = h.until(ctx, turn, false); err != nil {
			return nil, err
		}
	}
	task, _, err := h.snapshot(ctx, turn, nil)
	return task, err
}

// SubscribeToTask streams the task of a turn that has not ended, and what
// happens in the turn until it has.
func (h a2aHandler) SubscribeToTask(ctx context.Context, request *a2a.SubscribeToTaskRequest) iter.Seq2[a2a.Event, error] {
	return func(yield func(a2a.Event, error) bool) {
		finishBody(ctx)
		release, err := h.request(ctx, false)
		if err != nil {
			yield(nil, err)
			return
		}
		turn, _, err := h.turnOf(ctx, request.ID)
		release()
		switch {
		case err != nil:
			yield(nil, err)
		case turn.EndedAt != nil:
			yield(nil, errTaskEnded)
		default:
			h.stream(ctx, turn, nil, nil, yield)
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
