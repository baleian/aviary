package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/events"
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
	if last != nil {
		turn := turnShown(*last)
		shown.LastTurn = &turn
	}
	return shown
}

func canAnswer(turn store.Turn) bool {
	return turn.EndedAt == nil && turn.CancelRequestedAt == nil && turn.Failure == nil
}

func executionOf(turn store.Turn) string {
	switch {
	case turn.EndedAt == nil:
		if turn.Quarantined {
			return v1.ExecutionQuarantined
		}
		if !canAnswer(turn) {
			return v1.ExecutionStopping
		}
	case turn.OutcomeUnknown:
		return v1.ExecutionUnknown
	case turn.State != store.TurnCompleted:
		if turn.ExecutionID != uuid.Nil {
			return v1.ExecutionGranted
		}
		return v1.ExecutionNotGranted
	}
	return ""
}

// The public running state includes preparation.
func turnShown(turn store.Turn) v1.Turn {
	state := turn.State
	if state == store.TurnDispatching {
		state = store.TurnRunning
	}
	shown := v1.Turn{
		ID: turn.ID.String(), Seq: turn.Seq, State: state, Waiting: turn.WaitingSince != nil && canAnswer(turn),
		Execution: executionOf(turn), Incomplete: turn.RecordIncomplete,
		CreatedAt: turn.CreatedAt, StartedAt: turn.StartedAt, EndedAt: turn.EndedAt,
	}
	if turn.Delegation.Parent != uuid.Nil {
		shown.ParentTurn = turn.Delegation.Parent.String()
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
	background, err := a.store.Background(ctx, ids)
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
		// Keep the time by which a list placed the session, since the next
		// page goes on from it.
		shown[i].WaitingSince = cmp.Or(session.WaitingSince, found.SessionWaitsSince)
		if shown[i].Owner, err = a.personShown(ctx, session.Owner, names); err != nil {
			return nil, err
		}
		if turn != nil {
			if shown[i].LastTurn.CancelledBy, err = a.cancellerShown(ctx, *turn, names); err != nil {
				return nil, err
			}
		}
		goes, ok := background[session.ID]
		if ok {
			shown[i].Background = &v1.Background{Running: goes.Running, Waiting: goes.Waiting, Responding: goes.Responding}
		}
		// What a turn asks comes before what its background work does, as in
		// the conversation.
		asked := found.Asked
		if asked == nil && goes.Waiting > 0 {
			asked = &goes.Asked
		}
		shown[i].WaitingFor = waitingForShown(asked)
		for _, server := range on[session.ID] {
			shown[i].McpServers = append(shown[i].McpServers, v1.SessionMcpServer{ID: server.ID.String(), Name: server.Name})
		}
	}
	return shown, nil
}

// waitingForShown returns what a session asks as a response shows it.
func waitingForShown(asked *store.Asked) *v1.WaitingFor {
	switch {
	case asked == nil:
		return nil
	case asked.Surface:
		return &v1.WaitingFor{Kind: v1.WaitingForSurface}
	}
	return &v1.WaitingFor{Kind: v1.WaitingForApproval, ToolKind: asked.ToolKind, Title: asked.Title, Description: asked.Description}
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
// those agents alone. With id, repeated in the same way, it lists those
// sessions of the space.
func (a *api) listSpaceSessions(w http.ResponseWriter, r *http.Request) error {
	if r.URL.Query().Has("id") {
		return a.respondNamedSessions(w, r)
	}
	ids, err := a.sessionAgents(r)
	if err != nil {
		return err
	}
	return a.respondSessions(w, r, ids)
}

// respondNamedSessions responds with the sessions of the space that the
// request names by their IDs. One that is not there is left out.
func (a *api) respondNamedSessions(w http.ResponseWriter, r *http.Request) error {
	space, err := a.sessionSpace(r)
	if err != nil {
		return err
	}
	if len(r.URL.Query()) > 1 {
		return invalid("id takes no other parameter beside it")
	}
	ids, err := queryIDs(r, "id")
	if err != nil {
		return err
	}
	if len(ids) > maxListed {
		return invalid(fmt.Sprintf("a request can name at most %d sessions", maxListed))
	}
	sessions, err := a.store.SpaceSessions(r.Context(), space, ids)
	if err != nil {
		return err
	}
	return a.respondSessionList(w, r, sessions)
}

// sessionSpace returns the space that the path names, if the caller may read
// its sessions.
func (a *api) sessionSpace(r *http.Request) (uuid.UUID, error) {
	space, err := a.store.SpaceNamed(r.Context(), r.PathValue("space"))
	if errors.Is(err, store.ErrNotFound) {
		return uuid.Nil, noSpace(r.PathValue("space"))
	}
	if err != nil {
		return uuid.Nil, err
	}
	return space.ID, a.mayInNamed(r.Context(), space.ID, memberRole)
}

// sessionAgents restricts both the list and its statistics to the same
// agents, after checking access to the space.
func (a *api) sessionAgents(r *http.Request) ([]uuid.UUID, error) {
	space, err := a.sessionSpace(r)
	if err != nil {
		return nil, err
	}
	asked, err := queryIDs(r, "agent")
	if err != nil {
		return nil, err
	}
	return a.store.SessionAgentIDs(r.Context(), space, asked)
}

// respondSessions responds with the sessions of the agents, newest first, a
// page at a time: limit sessions after the one that before names. With
// order=active, the sessions are in the order of when they were active last,
// and before names a session by its active_at and its ID, joined by a comma.
// order=inactive is the other way around.
// With order=waiting, those that have waited longest for an answer are first,
// and before names a session by its waiting_since in the same way. With
// order=tokens, those with the most tokens are first, but for the tokens that
// the model read again from its cache, and before begins with that number.
// Where callers sign in, mine=true lists only the caller's own. ended=true
// lists only the sessions that have ended, and ended=false only those that
// have not. called does the same for the sessions that agents opened. Search
// and status filters apply before pagination.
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
	called, err := queryChoice(r, "called")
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
	listing := store.Listing{Limit: limit, Ended: ended, Called: called, Search: search}
	for _, status := range query["status"] {
		switch status {
		case "waiting", "running", "queued", "failed", "background", "idle":
			if !slices.Contains(listing.Statuses, status) {
				listing.Statuses = append(listing.Statuses, status)
			}
		default:
			return invalid("status must be waiting, running, queued, failed, background or idle")
		}
	}
	before := query.Get("before")
	switch order := query.Get("order"); order {
	case "", "created":
		listing.Before, err = queryID(r, "before", uuid.Max)
	case "active":
		listing.Order = store.LatestActiveFirst
		listing.BeforeAt, listing.Before, err = sortedBefore(before, "active_at", rfc3339)
	case "inactive":
		listing.Order = store.LongestInactiveFirst
		listing.BeforeAt, listing.Before, err = sortedBefore(before, "active_at", rfc3339)
	case "waiting":
		listing.Order = store.LongestWaitingFirst
		listing.BeforeAt, listing.Before, err = sortedBefore(before, "waiting_since", rfc3339)
	case "tokens":
		listing.Order = store.MostTokensFirst
		listing.BeforeTokens, listing.Before, err = sortedBefore(before, "tokens", func(text string) (int64, error) {
			return strconv.ParseInt(text, 10, 64)
		})
	default:
		err = invalid("order must be created, active, inactive, waiting or tokens")
	}
	if err != nil {
		return err
	}
	if (mine || needsResponse) && a.signingIn() {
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
		listing.Ownerless = !a.signingIn()
	}
	if listing.Order == store.LongestWaitingFirst && !slices.Equal(listing.Statuses, []string{"waiting"}) {
		return invalid("order=waiting takes needs_response=true, or waiting as the only status")
	}
	sessions, err := a.store.Sessions(r.Context(), agents, listing)
	if err != nil {
		return err
	}
	return a.respondSessionList(w, r, sessions)
}

// sortedBefore returns what before names a session by in a list that is not
// in the order of IDs: what the list goes by, which parse reads, and the ID.
// Without before, both are zero.
func sortedBefore[T any](before, by string, parse func(string) (T, error)) (value T, id uuid.UUID, err error) {
	if before == "" {
		return value, id, nil
	}
	first, last, _ := strings.Cut(before, ",")
	if value, err = parse(first); err == nil {
		id, err = uuid.Parse(last)
	}
	if err != nil {
		err = invalid("before must be the " + by + " and the id of a session, joined by a comma")
	}
	return value, id, err
}

func rfc3339(text string) (time.Time, error) {
	return time.Parse(time.RFC3339Nano, text)
}

func (a *api) respondSessionList(w http.ResponseWriter, r *http.Request, sessions []store.Session) error {
	shown, err := a.sessionsShown(r.Context(), sessions...)
	if err != nil {
		return err
	}
	respond(w, http.StatusOK, v1.Sessions{Sessions: shown})
	return nil
}

// errNotOwner refuses to act in a session to a caller who may only read it.
var errNotOwner = refusal(http.StatusForbidden, "forbidden", "only the session's owner may do this")

// session returns the session that the path names, if the caller may read
// it: where callers sign in, an editor or a member of its agent's space, or
// an administrator.
func (a *api) session(r *http.Request) (store.Session, error) {
	return a.sessionFor(r, memberRole)
}

func (a *api) sessionFor(r *http.Request, need role) (store.Session, error) {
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
	return session, a.mayIn(r.Context(), agent.Space, need)
}

func (a *api) ownedSession(r *http.Request, need role) (store.Session, error) {
	session, err := a.sessionFor(r, need)
	if err == nil && !a.owns(r.Context(), session) {
		err = errNotOwner
	}
	return session, err
}

func (a *api) sessionToManage(r *http.Request) (store.Session, error) {
	session, err := a.session(r)
	if err == nil && !a.mayManage(r.Context(), session) {
		err = errForbidden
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

// listCalls lists the turns that the session's agent began with agents over
// A2A, newest first, a page at a time. Those with agents of spaces that the
// caller does not see are left out.
func (a *api) listCalls(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	session, err := a.session(r)
	if err != nil {
		return err
	}
	limit, err := queryNumber(r, "limit", defaultListed, maxListed)
	if err != nil {
		return err
	}
	before, err := queryID(r, "before", uuid.Max)
	if err != nil {
		return err
	}
	sees, err := a.spacesWith(ctx, memberRole)
	if err != nil {
		return err
	}
	spaces, err := a.store.Spaces(ctx)
	if err != nil {
		return err
	}
	var seen []uuid.UUID
	for _, space := range spaces {
		if sees(space.ID) {
			seen = append(seen, space.ID)
		}
	}
	calls, err := a.store.Calls(ctx, session.ID, seen, before, limit)
	if err != nil {
		return err
	}
	sessions := make([]store.Session, len(calls))
	for i, call := range calls {
		sessions[i] = call.Session
	}
	in, err := a.sessionsShown(ctx, sessions...)
	if err != nil {
		return err
	}
	names := map[store.Person]string{}
	shown := make([]v1.Call, len(calls))
	for i, call := range calls {
		shown[i] = v1.Call{Turn: turnShown(call.Turn), Session: in[i]}
		if shown[i].Turn.CancelledBy, err = a.cancellerShown(ctx, call.Turn, names); err != nil {
			return err
		}
	}
	respond(w, http.StatusOK, v1.Calls{Calls: shown})
	return nil
}

// maxTitle is the most characters of a session's title.
const maxTitle = 200

// replaceSession gives the session the title of the body, which is a
// session, and returns it. A client changes nothing else of a session.
func (a *api) replaceSession(w http.ResponseWriter, r *http.Request) error {
	session, err := a.ownedSession(r, memberRole)
	if err != nil {
		return err
	}
	var body v1.Session
	if err := decode(w, r, &body); err != nil {
		return err
	}
	if strings.TrimSpace(body.Title) == "" || utf8.RuneCountInString(body.Title) > maxTitle {
		return invalid(fmt.Sprintf("title must not be blank, nor have more than %d characters", maxTitle))
	}
	if err := a.store.SetSessionTitle(r.Context(), session.ID, body.Title); err != nil {
		return err
	}
	session.Title = body.Title
	return a.respondSession(w, r, session)
}

// setSessionMcpServer turns an MCP server of the space on or off for the
// session's next turns, and returns the session.
func (a *api) setSessionMcpServer(w http.ResponseWriter, r *http.Request) error {
	session, err := a.ownedSession(r, editorRole)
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
	session, err := a.ownedSession(r, editorRole)
	if err != nil {
		return err
	}
	if err := a.store.ResetSessionMcpServers(r.Context(), session.ID); err != nil {
		return err
	}
	return a.respondSession(w, r, session)
}

// endSession ends the session and returns it. Its sandbox is deleted now, or
// as soon as it can be.
func (a *api) endSession(w http.ResponseWriter, r *http.Request) error {
	session, err := a.sessionToManage(r)
	if err != nil {
		return err
	}
	session, err = a.driver.EndSession(r.Context(), session.ID)
	if err != nil {
		return err
	}
	return a.respondSession(w, r, session)
}

// deleteSession deletes the record of a session that has ended: the session,
// its turns with what was said in them, and the files that its messages
// named. Whoever may end the session may delete its record.
func (a *api) deleteSession(w http.ResponseWriter, r *http.Request) error {
	session, err := a.sessionToManage(r)
	if err != nil {
		return err
	}
	if err := a.driver.DeleteSession(r.Context(), session.ID); err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// listTurns reads saved history in bulk. Only the active turn can have
// more output beyond its checkpoint.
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
	if selector := r.URL.Query().Get("turn"); selector != "" {
		id, err := uuid.Parse(selector)
		if err != nil || r.URL.Query().Has("before") {
			return invalid("specify a turn ID without before")
		}
		owner, seq, err := a.store.TurnPosition(r.Context(), session.AgentID, id)
		if err != nil {
			return err
		}
		if owner != session.ID {
			return errNotFound
		}
		before, limit = seq+1, 1
	}
	return a.turnPage(w, r, session.ID, before, limit)
}

// queuedTurn tells what a turn waits for in the queue. The titles of a
// person's sessions, which can be in other spaces, are for that person only.
func (a *api) queuedTurn(w http.ResponseWriter, r *http.Request) error {
	session, err := a.session(r)
	if err != nil {
		return err
	}
	id, err := pathID(r, "turn")
	if err != nil {
		return err
	}
	ctx := r.Context()
	turn, err := a.store.Turn(ctx, id)
	if err != nil {
		return err
	}
	if turn.SessionID != session.ID {
		return errNotFound
	}
	var shown v1.Queued
	if turn.State == store.TurnQueued {
		waiting, err := a.driver.Waits(ctx, turn)
		if err != nil {
			return err
		}
		shown.WaitsFor, shown.Limit = waiting.For, waiting.Limit
		if personOf(ctx) == turn.Sender {
			for _, holder := range waiting.Holders {
				shown.Sessions = append(shown.Sessions, v1.ActiveSession{
					ID: holder.ID.String(), AgentID: holder.AgentID.String(), Space: holder.Space, Title: holder.Title, At: holder.By,
				})
			}
		}
	}
	respond(w, http.StatusOK, shown)
	return nil
}

// sessionEvents streams the session's events, as server-sent events: first
// the session and its background work as they are, then a session, work or
// approval event each time that one changes, an output event as work has more
// events, a task event as each turn of the session is queued, with its sender where
// callers sign in, a context event as the session's harness tells how full
// its context is, a title event as it gives the conversation a title, a
// sandbox event as the session's sandbox is readied for a turn, and a
// resources event as a turn's runner tells how much of the sandbox's CPU and
// memory is in use. A client that reconnects with Last-Event-ID gets the
// task, context, title, sandbox and resources events after that one, and a
// new client those that come after it, with the newest context, title,
// sandbox and resources events that the log holds. The stream ends after the
// session ends, when its life is over, when the client falls behind or
// changes may have been missed, and when the Supervisor stops.
func (a *api) sessionEvents(w http.ResponseWriter, r *http.Request) error {
	session, err := a.session(r)
	if err != nil {
		return err
	}
	ctx, stop := a.untilStopping(r.Context())
	var reader sync.WaitGroup
	defer reader.Wait()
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
	if after == events.Start {
		last, held, err := a.events.SessionSnapshot(ctx, session.ID)
		if err != nil {
			return err
		}
		after = last
		for _, event := range held {
			name, shown := sessionEventShown(event)
			if name == "" {
				continue
			}
			data, err := json.Marshal(shown)
			if err != nil {
				return err
			}
			newest[name] = told{name: name, data: data}
		}
	}
	if session, err = a.store.Session(ctx, session.ID); err != nil {
		return err
	}
	first, err := a.sessionTold(ctx, session)
	if err != nil {
		return err
	}
	begins := []told{first}
	if !first.last {
		background, err := a.backgroundTold(ctx, session.ID)
		if err != nil {
			return err
		}
		begins = append(begins, background)
	}
	for _, name := range []string{"context", "title", "sandbox", "resources"} {
		if event, ok := newest[name]; ok {
			begins = append(begins, event)
		}
	}
	if err := a.stayOpen(ctx); err != nil {
		return err
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	// The status is sent, so errors only end the stream.
	for _, event := range begins {
		if writeEvent(w, "", event) != nil || event.last {
			return nil
		}
	}
	logged := make(chan []events.Event)
	reader.Go(func() {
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
	})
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
	case events.SessionTitle:
		var told events.TitleTold
		if json.Unmarshal([]byte(event.Data), &told) != nil {
			return "", nil
		}
		return "title", v1.TitleEvent(told)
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
