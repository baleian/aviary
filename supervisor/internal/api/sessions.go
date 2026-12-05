package api

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"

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
		CreatedAt: session.CreatedAt, EndedAt: session.EndedAt, EndReason: session.EndReason,
		Sandbox: session.SandboxState,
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

// turnShown returns the turn as a response shows it. A turn that waits for a
// Supervisor to follow it is running.
func turnShown(turn store.Turn) v1.Turn {
	state := turn.State
	if state == store.TurnDispatching {
		state = store.TurnRunning
	}
	return v1.Turn{
		ID: turn.ID.String(), State: state, Waiting: turn.WaitingSince != nil && turn.EndedAt == nil,
		CreatedAt: turn.CreatedAt, EndedAt: turn.EndedAt,
	}
}

// sessionsShown returns the sessions as a response shows them, each with its
// newest turn.
func (a *api) sessionsShown(r *http.Request, sessions ...store.Session) ([]v1.Session, error) {
	ids := make([]uuid.UUID, len(sessions))
	for i, session := range sessions {
		ids[i] = session.ID
	}
	last, err := a.store.LastTurns(r.Context(), ids)
	if err != nil {
		return nil, err
	}
	shown := make([]v1.Session, len(sessions))
	for i, session := range sessions {
		var turn *store.Turn
		if found, ok := last[session.ID]; ok {
			turn = &found
		}
		shown[i] = sessionShown(session, turn)
	}
	return shown, nil
}

// listSessions lists the agent's sessions, newest first, a page at a time:
// limit sessions with IDs below before. Where callers sign in, it lists the
// caller's own, and every session to an administrator.
func (a *api) listSessions(w http.ResponseWriter, r *http.Request) error {
	agent, err := a.agent(r, memberRole)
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
	var sessions []store.Session
	if a.everything(r.Context()) {
		sessions, err = a.store.Sessions(r.Context(), agent.ID, before, limit)
	} else {
		sessions, err = a.store.OwnedSessions(r.Context(), agent.ID, personOf(r.Context()), before, limit)
	}
	if err != nil {
		return err
	}
	shown, err := a.sessionsShown(r, sessions...)
	if err != nil {
		return err
	}
	respond(w, http.StatusOK, v1.Sessions{Sessions: shown})
	return nil
}

// session returns the session that the path names, if the caller may read
// it: where callers sign in, its owner, who must be a member or an editor of
// its agent's space, or an administrator.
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
	if err := a.mayIn(r.Context(), agent.Space, memberRole); err != nil {
		return store.Session{}, err
	}
	if !a.mayUseSession(r.Context(), session) {
		return store.Session{}, errNotFound
	}
	return session, nil
}

func (a *api) getSession(w http.ResponseWriter, r *http.Request) error {
	session, err := a.session(r)
	if err != nil {
		return err
	}
	shown, err := a.sessionsShown(r, session)
	if err != nil {
		return err
	}
	respond(w, http.StatusOK, shown[0])
	return nil
}

// endSession ends the session and deletes its sandbox, and returns the ended
// session. Ending a session that has ended deletes its sandbox if that
// failed before.
func (a *api) endSession(w http.ResponseWriter, r *http.Request) error {
	session, err := a.session(r)
	if err != nil {
		return err
	}
	session, err = a.driver.EndSession(r.Context(), session.ID)
	if err != nil {
		return err
	}
	shown, err := a.sessionsShown(r, session)
	if err != nil {
		return err
	}
	respond(w, http.StatusOK, shown[0])
	return nil
}

// sessionEvents streams the session's events, as server-sent events: a task
// event as each turn of the session is queued, with its sender where callers
// sign in. A client that reconnects with Last-Event-ID gets the events after
// that one, and a new client only those that come after it. The stream ends
// when the client leaves or the Supervisor stops.
func (a *api) sessionEvents(w http.ResponseWriter, r *http.Request) error {
	session, err := a.session(r)
	if err != nil {
		return err
	}
	ctx, stop := a.untilStopping(r.Context())
	defer stop()
	after := r.Header.Get("Last-Event-ID")
	for after == "" {
		// The events that the log holds already, which a new client skips.
		held, err := a.events.ReadSession(ctx, session.ID, after, 0)
		if err != nil {
			return err
		}
		if len(held) == 0 {
			break
		}
		after = held[len(held)-1].ID
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	for {
		if flusher != nil {
			flusher.Flush()
		}
		batch, err := a.events.ReadSession(ctx, session.ID, after, keepalive)
		switch {
		case ctx.Err() != nil:
			return nil
		case err != nil:
			// The response has begun: the client sees the stream end.
			slog.ErrorContext(ctx, "read the events of a session", "session", session.ID, "error", err)
			return nil
		case len(batch) == 0:
			fmt.Fprint(w, ": keep-alive\n\n")
			continue
		}
		for _, event := range batch {
			after = event.ID
			var told events.SessionTold
			if event.Type != events.SessionTurn || json.Unmarshal([]byte(event.Data), &told) != nil {
				continue
			}
			shown := v1.SessionEvent{Task: told.Turn.String()}
			if told.Sender != nil {
				shown.Sender = &v1.Sender{Issuer: told.Sender.Issuer, Subject: told.Sender.Subject, Name: told.SenderName}
			}
			data, err := json.Marshal(shown)
			if err != nil {
				return nil
			}
			fmt.Fprintf(w, "id: %s\nevent: task\ndata: %s\n\n", event.ID, data)
		}
	}
}
