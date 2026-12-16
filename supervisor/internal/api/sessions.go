package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/events"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

// sessionShown returns the session as a response shows it, with its newest
// turn if it has one.
func sessionShown(session store.Session, last *store.Turn) v1.Session {
	shown := v1.Session{
		ID: session.ID.String(), AgentID: session.AgentID.String(), Title: session.Title,
		CreatedAt: session.CreatedAt, ActiveAt: session.ActiveAt, EndedAt: session.EndedAt, EndReason: session.EndReason,
		Sandbox: session.SandboxState, Usage: v1.Usage(session.Usage),
	}
	if session.Parent != uuid.Nil {
		shown.ParentSession, shown.RootSession = session.Parent.String(), session.Root.String()
	}
	if session.ForkedFrom != uuid.Nil {
		shown.ForkedFrom = session.ForkedFrom.String()
	}
	if session.Snapshot != "" {
		shown.SnapshotUntil = session.SnapshotUntil
	}
	if last != nil {
		turn := turnShown(*last)
		shown.LastTurn = &turn
	}
	return shown
}

// turnShown returns the turn as a response shows it. A turn that waits for a
// Supervisor to follow it is running.
func turnShown(turn store.Turn) v1.Turn {
	state := turn.State
	if state == store.TurnDispatching {
		state = store.TurnRunning
	}
	shown := v1.Turn{
		ID: turn.ID.String(), Seq: turn.Seq, State: state, Waiting: turn.WaitingSince != nil && turn.EndedAt == nil,
		CreatedAt: turn.CreatedAt, StartedAt: turn.StartedAt, EndedAt: turn.EndedAt,
	}
	if turn.StopReason != nil {
		shown.StopReason = *turn.StopReason
	}
	if turn.Failure != nil {
		shown.Failure = &v1.Failure{Reason: turn.Failure.Reason, Message: turn.Failure.Message, Data: turn.Failure.Data}
	}
	if turn.Usage != nil {
		usage := v1.Usage(*turn.Usage)
		shown.Usage = &usage
	}
	return shown
}

// sessionsShown returns the sessions as a response shows them, each with its
// owner, its newest turn and the MCP servers on for its next turns.
func (a *api) sessionsShown(ctx context.Context, sessions ...store.Session) ([]v1.Session, error) {
	ids := make([]uuid.UUID, len(sessions))
	for i, session := range sessions {
		ids[i] = session.ID
	}
	last, err := a.store.LastTurns(ctx, ids)
	if err != nil {
		return nil, err
	}
	on, err := a.store.SessionMcpServers(ctx, ids)
	if err != nil {
		return nil, err
	}
	names := map[store.Person]string{}
	shown := make([]v1.Session, len(sessions))
	for i, session := range sessions {
		var turn *store.Turn
		found, ok := last[session.ID]
		if ok {
			turn = &found.Turn
		}
		shown[i] = sessionShown(session, turn)
		if found.WaitingTurnID != nil {
			shown[i].WaitingTurnID = found.WaitingTurnID.String()
		}
		if shown[i].Owner, err = a.personShown(ctx, session.Owner, names); err != nil {
			return nil, err
		}
		if turn != nil {
			if shown[i].LastTurn.CancelledBy, err = a.cancellerShown(ctx, *turn, names); err != nil {
				return nil, err
			}
		}
		for _, server := range on[session.ID] {
			shown[i].McpServers = append(shown[i].McpServers, v1.SessionMcpServer{ID: server.ID.String(), Name: server.Name})
		}
	}
	return shown, nil
}

// personShown returns the person as a response shows the sender of a turn or
// the owner of a session, with the name that the store keeps for them, or
// nil for no one. names holds the names read so far.
func (a *api) personShown(ctx context.Context, person store.Person, names map[store.Person]string) (*v1.Sender, error) {
	if person.IsZero() {
		return nil, nil
	}
	name, found := names[person]
	if !found {
		var err error
		if name, err = a.store.Name(ctx, person); err != nil {
			return nil, err
		}
		names[person] = name
	}
	return &v1.Sender{Issuer: person.Issuer, Subject: person.Subject, Name: name}, nil
}

// cancellerShown returns who cancelled the turn, as a response shows them, if
// it ended cancelled at someone's request. names holds the names read so far.
func (a *api) cancellerShown(ctx context.Context, turn store.Turn, names map[store.Person]string) (*v1.Sender, error) {
	if turn.State != store.TurnCancelled {
		return nil, nil
	}
	return a.personShown(ctx, turn.CancelledBy, names)
}

// respondSession responds with the session as a response shows it.
func (a *api) respondSession(w http.ResponseWriter, r *http.Request, session store.Session) error {
	shown, err := a.sessionsShown(r.Context(), session)
	if err != nil {
		return err
	}
	respond(w, http.StatusOK, shown[0])
	return nil
}

// listSessions lists the agent's sessions, as respondSessions does.
func (a *api) listSessions(w http.ResponseWriter, r *http.Request) error {
	agent, err := a.agent(r, memberRole)
	if err != nil {
		return err
	}
	return a.respondSessions(w, r, []uuid.UUID{agent.ID})
}

// listSpaceSessions lists the sessions of the space's agents, as
// respondSessions does, to whoever has a role in the space. With the query
// parameter agent, which a request may repeat, it lists the sessions of
// those agents alone.
func (a *api) listSpaceSessions(w http.ResponseWriter, r *http.Request) error {
	space, err := a.store.SpaceNamed(r.Context(), r.PathValue("space"))
	if errors.Is(err, store.ErrNotFound) {
		return noSpace(r.PathValue("space"))
	}
	if err != nil {
		return err
	}
	if err := a.mayInNamed(r.Context(), space.ID, memberRole); err != nil {
		return err
	}
	agents, err := a.store.Agents(r.Context(), space.ID)
	if err != nil {
		return err
	}
	asked, err := queryIDs(r, "agent")
	if err != nil {
		return err
	}
	ids := make([]uuid.UUID, 0, len(agents))
	for _, agent := range agents {
		// The agents that the request names are of the space, or have no
		// sessions in its list.
		if asked == nil || slices.Contains(asked, agent.ID) {
			ids = append(ids, agent.ID)
		}
	}
	return a.respondSessions(w, r, ids)
}

// respondSessions responds with the sessions of the agents, newest first, a
// page at a time: limit sessions after the one that before names. With
// order=active, the sessions are in the order of when they were active last,
// and before names a session by its active_at and its ID, joined by a comma.
// Where callers sign in, mine=true lists only the caller's own. ended=true
// lists only the sessions that have ended, and ended=false only those that
// have not. Search and status filters apply before pagination.
func (a *api) respondSessions(w http.ResponseWriter, r *http.Request, agents []uuid.UUID) error {
	limit, err := queryNumber(r, "limit", defaultListed, maxListed)
	if err != nil {
		return err
	}
	mine, err := queryBool(r, "mine")
	if err != nil {
		return err
	}
	ended, err := queryChoice(r, "ended")
	if err != nil {
		return err
	}
	needsResponse, err := queryBool(r, "needs_response")
	if err != nil {
		return err
	}
	query := r.URL.Query()
	search := strings.TrimSpace(query.Get("q"))
	if !utf8.ValidString(search) || strings.ContainsRune(search, 0) {
		return invalid("q must be UTF-8 text without a null character")
	}
	listing := store.Listing{Limit: limit, Ended: ended, Search: search}
	for _, status := range query["status"] {
		switch status {
		case "waiting", "running", "queued", "failed", "idle":
			if !slices.Contains(listing.Statuses, status) {
				listing.Statuses = append(listing.Statuses, status)
			}
		default:
			return invalid("status must be waiting, running, queued, failed or idle")
		}
	}
	switch order := query.Get("order"); order {
	case "", "created":
		if listing.Before, err = queryID(r, "before", uuid.Max); err != nil {
			return err
		}
	case "active":
		listing.Active = true
		if before := query.Get("before"); before != "" {
			at, id, _ := strings.Cut(before, ",")
			listing.ActiveBefore, err = time.Parse(time.RFC3339Nano, at)
			if err == nil {
				listing.Before, err = uuid.Parse(id)
			}
			if err != nil {
				return invalid("before must be the active_at and the id of a session, joined by a comma")
			}
		}
	default:
		return invalid("order must be created or active")
	}
	// As in mayActIn, only the owner can answer unless the caller may
	// act in every session. An administrator can still ask for mine alone.
	if (mine && a.signingIn()) || (needsResponse && !a.everything(r.Context())) {
		listing.Owner = personOf(r.Context())
		if listing.Owner.IsZero() {
			return errNotOwner
		}
	}
	if needsResponse {
		if len(listing.Statuses) != 0 && !slices.Contains(listing.Statuses, "waiting") {
			respond(w, http.StatusOK, v1.Sessions{Sessions: []v1.Session{}})
			return nil
		}
		listing.Statuses = []string{"waiting"}
	}
	sessions, err := a.store.Sessions(r.Context(), agents, listing)
	if err != nil {
		return err
	}
	shown, err := a.sessionsShown(r.Context(), sessions...)
	if err != nil {
		return err
	}
	respond(w, http.StatusOK, v1.Sessions{Sessions: shown})
	return nil
}

// errNotOwner refuses to act in a session to a caller who may only read it.
var errNotOwner = refusal(http.StatusForbidden, "forbidden", "only the session's owner and administrators may do this")

// session returns the session that the path names, if the caller may read
// it: where callers sign in, an editor or a member of its agent's space, or
// an administrator.
func (a *api) session(r *http.Request) (store.Session, error) {
	id, err := pathID(r, "session")
	if err != nil {
		return store.Session{}, err
	}
	session, err := a.store.Session(r.Context(), id)
	if err != nil {
		return store.Session{}, err
	}
	agent, err := a.store.Agent(r.Context(), session.AgentID)
	if err != nil {
		return store.Session{}, err
	}
	return session, a.mayIn(r.Context(), agent.Space, memberRole)
}

// sessionToAct returns the session that the path names, if the caller may
// read it, as session does, and act in it, as mayActIn tells.
func (a *api) sessionToAct(r *http.Request) (store.Session, error) {
	session, err := a.session(r)
	if err == nil && !a.mayActIn(r.Context(), session) {
		err = errNotOwner
	}
	return session, err
}

func (a *api) getSession(w http.ResponseWriter, r *http.Request) error {
	session, err := a.session(r)
	if err != nil {
		return err
	}
	return a.respondSession(w, r, session)
}

// maxTitle is the most characters of a session's title.
const maxTitle = 200

// replaceSession gives the session the title of the body, which is a
// session, and returns it. A client changes nothing else of a session.
func (a *api) replaceSession(w http.ResponseWriter, r *http.Request) error {
	session, err := a.sessionToAct(r)
	if err != nil {
		return err
	}
	var body v1.Session
	if err := decode(w, r, &body); err != nil {
		return err
	}
	if utf8.RuneCountInString(body.Title) > maxTitle {
		return invalid(fmt.Sprintf("title must have at most %d characters", maxTitle))
	}
	if err := a.store.SetSessionTitle(r.Context(), session.ID, body.Title); err != nil {
		return err
	}
	session.Title = body.Title
	return a.respondSession(w, r, session)
}

// errMayNotSet refuses to change the MCP servers of a session to a caller who
// may read it.
var errMayNotSet = refusal(http.StatusForbidden, "forbidden",
	"only administrators, and the session's owner if an editor of the space, change the session's MCP servers")

// sessionToSet returns the session that the path names if the caller may
// change what its turns use: an administrator, or its owner if an editor of
// its agent's space, since the MCP servers of the space carry the values
// that its editors gave them. A member's sessions use their agent's.
func (a *api) sessionToSet(r *http.Request) (store.Session, error) {
	session, err := a.session(r)
	if err != nil {
		return store.Session{}, err
	}
	if !a.mayActIn(r.Context(), session) {
		return store.Session{}, errMayNotSet
	}
	agent, err := a.store.Agent(r.Context(), session.AgentID)
	if err != nil {
		return store.Session{}, err
	}
	switch err := a.mayIn(r.Context(), agent.Space, editorRole); {
	case errors.Is(err, errForbidden):
		return store.Session{}, errMayNotSet
	case err != nil:
		return store.Session{}, err
	}
	return session, nil
}

// setSessionMcpServer turns an MCP server of the space on or off for the
// session's next turns, and returns the session.
func (a *api) setSessionMcpServer(w http.ResponseWriter, r *http.Request) error {
	session, err := a.sessionToSet(r)
	if err != nil {
		return err
	}
	server, err := pathID(r, "server")
	if err != nil {
		return err
	}
	var body v1.McpServerSwitch
	if err := decode(w, r, &body); err != nil {
		return err
	}
	if body.Enabled == nil {
		return invalid("enabled is required")
	}
	err = a.store.SetSessionMcpServer(r.Context(), session.ID, server, *body.Enabled)
	if errors.Is(err, store.ErrNoMcpServer) {
		return errNotFound
	}
	if err != nil {
		return err
	}
	return a.respondSession(w, r, session)
}

// resetSessionMcpServers gives the session's next turns its agent's MCP
// servers again, and returns the session.
func (a *api) resetSessionMcpServers(w http.ResponseWriter, r *http.Request) error {
	session, err := a.sessionToSet(r)
	if err != nil {
		return err
	}
	if err := a.store.ResetSessionMcpServers(r.Context(), session.ID); err != nil {
		return err
	}
	return a.respondSession(w, r, session)
}

// endSession ends the session and deletes its sandbox, and returns the ended
// session. Ending a session that has ended deletes its sandbox if that
// failed before.
func (a *api) endSession(w http.ResponseWriter, r *http.Request) error {
	session, err := a.sessionToAct(r)
	if err != nil {
		return err
	}
	session, err = a.driver.EndSession(r.Context(), session.ID)
	if err != nil {
		return err
	}
	return a.respondSession(w, r, session)
}

// errNoSnapshot refuses to fork an ended session whose snapshot is gone.
var errNoSnapshot = refusal(http.StatusConflict, "no_snapshot", "the session's snapshot is no longer kept, so it cannot be forked")

// forkSession opens a session that goes on from the session's last turn,
// owned by the caller, and returns it. The body, which a request may go
// without, gives the fork a title of its own. Whoever may read the session
// may fork it.
func (a *api) forkSession(w http.ResponseWriter, r *http.Request) error {
	session, err := a.session(r)
	if err != nil {
		return err
	}
	var body v1.Fork
	if r.ContentLength != 0 {
		if err := decode(w, r, &body); err != nil {
			return err
		}
	}
	if body.Title != nil && utf8.RuneCountInString(*body.Title) > maxTitle {
		return invalid(fmt.Sprintf("title must have at most %d characters", maxTitle))
	}
	forked, err := a.driver.Fork(r.Context(), session.ID, personOf(r.Context()), body.Title)
	switch {
	case errors.Is(err, driver.ErrNoSandbox):
		return errNoSandbox
	case errors.Is(err, driver.ErrNoSnapshot):
		return errNoSnapshot
	case errors.Is(err, sandbox.ErrNoWorker):
		return errNoRoom
	case errors.Is(err, sandbox.ErrCrashed), errors.Is(err, sandbox.ErrOperating):
		return errSandboxBusy
	case err != nil:
		return err
	}
	shown, err := a.sessionsShown(r.Context(), forked)
	if err != nil {
		return err
	}
	respond(w, http.StatusCreated, shown[0])
	return nil
}

// deleteSession deletes the record of a session that has ended: the session,
// its turns with what was said in them, and the files that its messages
// named. Whoever may end the session may delete its record.
func (a *api) deleteSession(w http.ResponseWriter, r *http.Request) error {
	session, err := a.sessionToAct(r)
	if err != nil {
		return err
	}
	if err := a.driver.DeleteSession(r.Context(), session.ID); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// listTurns lists the session's turns, newest first, a page at a time: limit
// turns with numbers below before. Each has its message, as its sender sent
// it, and its items: from the store once the turn's record is written there,
// and else as the turn's events in the log have them so far.
func (a *api) listTurns(w http.ResponseWriter, r *http.Request) error {
	session, err := a.session(r)
	if err != nil {
		return err
	}
	limit, err := queryNumber(r, "limit", defaultListed, maxListed)
	if err != nil {
		return err
	}
	before, err := queryNumber(r, "before", math.MaxInt32, math.MaxInt32)
	if err != nil {
		return err
	}
	ctx := r.Context()
	turns, err := a.store.Turns(ctx, session.ID, before, limit)
	if err != nil {
		return err
	}
	ids := make([]uuid.UUID, len(turns))
	for i, turn := range turns {
		ids[i] = turn.ID
	}
	messages, err := a.store.MessagesOf(ctx, ids)
	if err != nil {
		return err
	}
	items, err := a.store.ItemsOf(ctx, ids)
	if err != nil {
		return err
	}
	names := map[store.Person]string{}
	shown := make([]v1.Turn, len(turns))
	for i, turn := range turns {
		shown[i] = turnShown(turn)
		if shown[i].Message, err = addressedFiles(ctx, messages[turn.ID]); err != nil {
			return err
		}
		shown[i].Items, shown[i].Incomplete = items[turn.ID], turn.RecordIncomplete
		shown[i].ForgottenAt = turn.ForgottenAt
		if turn.ForgottenAfter != nil {
			shown[i].ForgottenAfter = *turn.ForgottenAfter
		}
		if turn.RecordedAt == nil {
			record, _, err := a.events.Record(ctx, turn.ID)
			if err != nil {
				return err
			}
			if shown[i].Items, err = record.Items(); err != nil {
				return err
			}
			if turn.EndedAt == nil {
				for _, request := range waitingIn(record) {
					if request.Surface != "" {
						shown[i].Surfaces = append(shown[i].Surfaces, request.Surface)
					}
				}
			}
		}
		if shown[i].Sender, err = a.personShown(ctx, turn.Sender, names); err != nil {
			return err
		}
		if shown[i].CancelledBy, err = a.cancellerShown(ctx, turn, names); err != nil {
			return err
		}
	}
	respond(w, http.StatusOK, v1.Turns{Turns: shown})
	return nil
}

// sessionEvents streams the session's events, as server-sent events: first
// the session as it is, then a session event each time that it changes, a
// task event as each turn of the session is queued, with its sender where
// callers sign in, a context event as the session's harness tells how full
// its context is, a sandbox event as the session's sandbox is readied for a
// turn, and a resources event as a turn's runner tells how much of the
// sandbox's CPU and memory is in use. A client that reconnects with
// Last-Event-ID gets the task, context, sandbox and resources events after
// that one, and a new client those that come after it, with the newest
// context, sandbox and resources events that the log holds. The stream ends
// after the session ends, when its life is over, when the client falls
// behind or changes may have been missed, and when the Supervisor stops.
func (a *api) sessionEvents(w http.ResponseWriter, r *http.Request) error {
	session, err := a.session(r)
	if err != nil {
		return err
	}
	ctx, stop := a.untilStopping(r.Context())
	defer stop()
	agent, err := a.store.Agent(ctx, session.AgentID)
	if err != nil {
		return err
	}
	// The watch begins before the session is read, once the store listens for
	// changes, so that a change after the read is told.
	watch := a.watching.addSession(session, agent)
	defer a.watching.remove(watch)
	if err := a.watching.untilListening(ctx); err != nil {
		return err
	}
	after := r.Header.Get("Last-Event-ID")
	newest := map[string]told{}
	for after == "" {
		// The events that the log holds already, which a new client skips but
		// for the newest context, sandbox and resources events.
		held, err := a.events.ReadSession(ctx, session.ID, after, 0)
		if err != nil {
			return err
		}
		if len(held) == 0 {
			break
		}
		for _, event := range held {
			if name, shown := sessionEventShown(event); name == "context" || name == "sandbox" || name == "resources" {
				data, err := json.Marshal(shown)
				if err != nil {
					return err
				}
				newest[name] = told{name: name, data: data}
			}
		}
		after = held[len(held)-1].ID
	}
	if session, err = a.store.Session(ctx, session.ID); err != nil {
		return err
	}
	first, err := a.sessionTold(ctx, session)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	// The status is sent, so errors only end the stream.
	if writeEvent(w, "", first) != nil || first.last {
		return nil
	}
	for _, name := range []string{"context", "sandbox", "resources"} {
		if event, ok := newest[name]; ok && writeEvent(w, "", event) != nil {
			return nil
		}
	}
	logged := make(chan []events.Event)
	go func() {
		defer close(logged)
		for from := after; ; {
			batch, err := a.events.ReadSession(ctx, session.ID, from, keepalive)
			if err != nil {
				if ctx.Err() == nil {
					slog.ErrorContext(ctx, "read the events of a session", "session", session.ID, "error", err)
				}
				return
			}
			if len(batch) == 0 {
				continue
			}
			from = batch[len(batch)-1].ID
			select {
			case logged <- batch:
			case <-ctx.Done():
				return
			}
		}
	}()
	ends := time.NewTimer(lifeOfAStream())
	defer ends.Stop()
	idle := time.NewTicker(keepalive)
	defer idle.Stop()
	for {
		if flusher != nil {
			flusher.Flush()
		}
		select {
		case batch, open := <-logged:
			if !open {
				return nil
			}
			for _, event := range batch {
				name, shown := sessionEventShown(event)
				if name == "" {
					continue
				}
				data, err := json.Marshal(shown)
				if err != nil {
					return nil
				}
				if writeEvent(w, event.ID, told{name: name, data: data}) != nil {
					return nil
				}
			}
			idle.Reset(keepalive)
		case event, open := <-watch.events:
			if !open || writeEvent(w, "", event) != nil || event.last {
				return nil
			}
			idle.Reset(keepalive)
		case <-idle.C:
			if _, err := fmt.Fprint(w, ": keep-alive\n\n"); err != nil {
				return nil
			}
		case <-ends.C:
			return nil
		case <-ctx.Done():
			return nil
		}
	}
}

// sessionEventShown returns the name and the data of an event of a session's
// stream as a client is told it, or no name for an event that clients are
// not told.
func sessionEventShown(event events.Event) (string, any) {
	switch event.Type {
	case events.SessionTurn:
		var told events.SessionTold
		if json.Unmarshal([]byte(event.Data), &told) != nil {
			return "", nil
		}
		shown := v1.SessionEvent{Task: told.Turn.String(), Seq: told.Seq}
		if told.Sender != nil {
			shown.Sender = &v1.Sender{Issuer: told.Sender.Issuer, Subject: told.Sender.Subject, Name: told.SenderName}
		}
		return "task", shown
	case events.SessionContext:
		var told events.ContextTold
		if json.Unmarshal([]byte(event.Data), &told) != nil {
			return "", nil
		}
		return "context", v1.ContextWindow{Used: told.Used, Size: told.Size}
	case events.SessionSandbox:
		var told events.SandboxTold
		if json.Unmarshal([]byte(event.Data), &told) != nil {
			return "", nil
		}
		return "sandbox", v1.SandboxEvent{Task: told.Turn.String(), State: told.State}
	case events.SessionResources:
		var told events.ResourcesTold
		if json.Unmarshal([]byte(event.Data), &told) != nil {
			return "", nil
		}
		return "resources", v1.Resources(told)
	}
	return "", nil
}
