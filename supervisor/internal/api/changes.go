package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store"
)

const (
	// settle is how long a change waits before it is told, so that the
	// changes of a moment are told as one.
	settle = 50 * time.Millisecond
	// behind is how many events may wait to be written to a stream. A
	// client that falls further behind loses its stream, and reads anew.
	behind = 64
)

// streamLife is how long a stream of changes lasts, or up to a quarter
// longer: the next one that its client opens checks the caller's token and
// roles again. It is a variable for tests.
var streamLife = 5 * time.Minute

// lifeOfAStream returns how long a stream that opens now lasts. Streams that
// open together, as after a Supervisor has stopped, do not end together.
func lifeOfAStream() time.Duration {
	return streamLife + rand.N(streamLife/4+1)
}

// change is what changed: its kind, as the store names it, and its ID.
type change struct {
	kind string
	id   uuid.UUID
}

// told is an event as a stream writes it: its name and its data. A stream
// ends after an event that is last. A space's stream tells an event that
// tells the space as its caller sees it, from space.
type told struct {
	name  string
	data  []byte
	last  bool
	space *store.Space
}

// deletedTold returns the event that tells that what changed is gone.
func deletedTold(kind string, id uuid.UUID) (told, error) {
	data, err := json.Marshal(v1.Deleted{Kind: kind, ID: id.String()})
	return told{name: "deleted", data: data}, err
}

// writeEvent writes a server-sent event, with its ID if it has one.
func writeEvent(w io.Writer, id string, event told) error {
	if id != "" {
		if _, err := fmt.Fprintf(w, "id: %s\n", id); err != nil {
			return err
		}
	}
	_, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.name, event.data)
	return err
}

// watching tells what changes to the streams that watch it.
type watching struct {
	// wake signals that there are changes to tell.
	wake chan struct{}
	// listened is closed once the store listens for changes. A stream opens
	// only then, so that it misses none.
	listened chan struct{}

	mu      sync.Mutex
	watches map[*watch]struct{}
	turns   map[uuid.UUID]map[chan struct{}]struct{}
	// changed are the changes that are not told yet, with the sessions of
	// those in a session, and the spaces of the others whose spaces the
	// store told.
	changed map[change]uuid.UUID
	// lost is set when changes may have been missed.
	lost bool
}

// watch is what a stream watches: a space, or a session, with its agent, of
// a space. Its events are closed when the stream is to end, as when its
// client falls behind.
type watch struct {
	space, agent, session uuid.UUID
	events                chan told
}

func newWatching() *watching {
	return &watching{
		wake: make(chan struct{}, 1), listened: make(chan struct{}),
		turns: make(map[uuid.UUID]map[chan struct{}]struct{}), watches: map[*watch]struct{}{}, changed: map[change]uuid.UUID{},
	}
}

// listening notes that the store listens for changes: at first, when streams
// may open, and again after it missed changes, when every watch ends. Only
// the store's watch calls it.
func (w *watching) listening() {
	select {
	case <-w.listened:
		w.lose()
	default:
		close(w.listened)
	}
}

// untilListening waits until the store listens for changes, or ctx is done.
func (w *watching) untilListening(ctx context.Context) error {
	select {
	case <-w.listened:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// addSpace begins a watch of the space.
func (w *watching) addSpace(space uuid.UUID) *watch {
	return w.add(&watch{space: space})
}

// addSession begins a watch of the session of the agent.
func (w *watching) addSession(session store.Session, agent store.Agent) *watch {
	return w.add(&watch{space: agent.Space, agent: agent.ID, session: session.ID})
}

func (w *watching) add(added *watch) *watch {
	added.events = make(chan told, behind)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.watches[added] = struct{}{}
	return added
}

// remove ends the watch, and reports whether it was on.
func (w *watching) remove(watch *watch) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, on := w.watches[watch]
	delete(w.watches, watch)
	return on
}

// matching returns the watches that match.
func (w *watching) matching(match func(*watch) bool) []*watch {
	w.mu.Lock()
	defer w.mu.Unlock()
	var matching []*watch
	for watch := range w.watches {
		if match(watch) {
			matching = append(matching, watch)
		}
	}
	return matching
}

// watched reports whether anything is watched.
func (w *watching) watched() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.watches) > 0
}

// watchTurns coalesces wake-ups for a session without building a session
// response for each task subscriber. The database supplies the actual state.
func (w *watching) watchTurns(session uuid.UUID) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.turns[session] == nil {
		w.turns[session] = make(map[chan struct{}]struct{})
	}
	w.turns[session][ch] = struct{}{}
	return ch, func() {
		w.mu.Lock()
		defer w.mu.Unlock()
		delete(w.turns[session], ch)
		if len(w.turns[session]) == 0 {
			delete(w.turns, session)
		}
	}
}

func (w *watching) wakeTurns(session uuid.UUID) {
	for ch := range w.turns[session] {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// note notes the change, to be told. Without watches, it is dropped.
func (w *watching) note(c store.Change) {
	w.mu.Lock()
	if c.Kind == store.KindSession {
		w.wakeTurns(c.ID)
	}
	watched := len(w.watches) > 0
	if watched {
		noted, in := change{c.Kind, c.ID}, c.Space
		if c.Session != uuid.Nil {
			in = c.Session
		}
		if known := w.changed[noted]; known == uuid.Nil || in != uuid.Nil {
			w.changed[noted] = in
		}
	}
	w.mu.Unlock()
	if watched {
		w.signal()
	}
}

// lose notes that changes may have been missed: every watch ends, and its
// client reads anew.
func (w *watching) lose() {
	w.mu.Lock()
	w.lost = true
	for id := range w.turns {
		w.wakeTurns(id)
	}
	w.mu.Unlock()
	w.signal()
}

func (w *watching) signal() {
	select {
	case w.wake <- struct{}{}:
	default:
		// A wake-up that waits covers this one.
	}
}

// take returns the changes noted since the last take, with their sessions or
// spaces, and whether changes may have been missed meanwhile.
func (w *watching) take() (map[change]uuid.UUID, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	taken, lost := maps.Clone(w.changed), w.lost
	clear(w.changed)
	w.lost = false
	return taken, lost
}

// send queues the event on the watch. A watch with no room ends instead:
// its client opens another stream, and reads anew. Only the goroutine of
// tellChanges sends and ends watches.
func (w *watching) send(watch *watch, event told) {
	select {
	case watch.events <- event:
	default:
		w.end(watch)
	}
}

// end ends the watch's stream.
func (w *watching) end(watch *watch) {
	if w.remove(watch) {
		close(watch.events)
	}
}

// endAll ends every watch's stream.
func (w *watching) endAll() {
	w.mu.Lock()
	all := slices.Collect(maps.Keys(w.watches))
	w.mu.Unlock()
	for _, watch := range all {
		w.end(watch)
	}
}

// tellChanges tells the changes that the store tells, in this Supervisor or
// another, to the streams that watch them, until ctx is done.
func (a *api) tellChanges(ctx context.Context) {
	for {
		select {
		case <-a.watching.wake:
		case <-ctx.Done():
			return
		}
		select {
		case <-time.After(settle):
		case <-ctx.Done():
			return
		}
		changed, lost := a.watching.take()
		if lost {
			a.watching.endAll()
		}
		for c, in := range changed {
			if ctx.Err() != nil {
				return
			}
			// A client sees a change that is not told when its stream ends
			// and it reads anew.
			if err := a.tellChange(ctx, c, in); err != nil && ctx.Err() == nil {
				slog.ErrorContext(ctx, "tell a change", "kind", c.kind, "id", c.id, "error", err)
			}
		}
	}
}

// spaceDeclared notes that the declaration of the named space came, changed
// or went: the roles in it, and its secret store.
func (a *api) spaceDeclared(ctx context.Context, name string) {
	if ctx.Err() != nil || !a.watching.watched() {
		return
	}
	space, err := a.store.SpaceNamed(ctx, name)
	if err != nil {
		// A space that the store does not have yet is told as it is made.
		return
	}
	a.watching.note(store.Change{Kind: store.KindSpace, ID: space.ID, Space: space.ID})
}

// tellChange reads what changed, once, and tells it to the streams that
// watch it: the streams of its space, and those of a session that changed.
// space is the space of what changed, if the store told it, or the session of
// what changed in one.
func (a *api) tellChange(ctx context.Context, c change, space uuid.UUID) error {
	switch c.kind {
	case store.KindWork, store.KindApproval, outputKind:
		return a.tellWork(ctx, c, space)
	case store.KindSession:
		return a.tellSession(ctx, c.id, space)
	case store.KindSpace:
		return a.tellSpace(ctx, c.id)
	}
	var event told
	switch c.kind {
	case store.KindAgent:
		agent, err := a.store.Agent(ctx, c.id)
		if err == nil && agent.DeletedAt == nil {
			space = agent.Space
			event, err = a.recordTold(ctx, "agent", agent.Space, func(name string) any { return agentShown(agent, name) })
		} else if err == nil || errors.Is(err, store.ErrNotFound) {
			event, err = deletedTold(c.kind, c.id)
		}
		if err != nil {
			return err
		}
		// The MCP servers of the agent's sessions follow the agent's.
		for _, watch := range a.watching.matching(func(watch *watch) bool { return watch.agent == c.id }) {
			if err := a.tellSession(ctx, watch.session, uuid.Nil); err != nil {
				return err
			}
		}
	case store.KindProvider:
		provider, err := a.store.Provider(ctx, c.id)
		switch {
		case err == nil:
			space = provider.Space
			event, err = a.recordTold(ctx, "provider", provider.Space, func(name string) any { return providerShown(provider, name) })
		case errors.Is(err, store.ErrNotFound):
			event, err = deletedTold(c.kind, c.id)
		}
		if err != nil {
			return err
		}
	case store.KindMcpServer:
		server, err := a.store.McpServer(ctx, c.id)
		switch {
		case err == nil:
			space = server.Space
			event, err = a.recordTold(ctx, "mcp_server", server.Space, func(name string) any { return serverShown(server, name) })
		case errors.Is(err, store.ErrNotFound):
			event, err = deletedTold(c.kind, c.id)
		}
		if err != nil {
			return err
		}
		// The agents that use the server name it.
		if space != uuid.Nil {
			agents, err := a.store.Agents(ctx, space)
			if err != nil {
				return err
			}
			for _, agent := range agents {
				if slices.Contains(agent.McpServers, c.id) {
					a.watching.note(store.Change{Kind: store.KindAgent, ID: agent.ID, Space: agent.Space})
				}
			}
		}
		// The sessions of the space name the servers that are on in them.
		for _, watch := range a.watching.matching(func(watch *watch) bool { return watch.session != uuid.Nil && watch.space == space }) {
			if err := a.tellSession(ctx, watch.session, uuid.Nil); err != nil {
				return err
			}
		}
	default:
		return nil
	}
	if space == uuid.Nil {
		return nil
	}
	for _, watch := range a.watching.matching(func(watch *watch) bool { return watch.session == uuid.Nil && watch.space == space }) {
		a.watching.send(watch, event)
	}
	return nil
}

// recordTold returns the event that tells a record of the space as shown
// gives it the space's name.
func (a *api) recordTold(ctx context.Context, name string, space uuid.UUID, shown func(space string) any) (told, error) {
	spaceName, err := a.spaceName(ctx, space)
	if err != nil {
		return told{}, err
	}
	data, err := json.Marshal(shown(spaceName))
	return told{name: name, data: data}, err
}

// tellSession reads the session and tells it to the streams of the session
// and of its space. A session that is gone ends its streams, and the
// streams of the space that it was in, if the store told it, are told so.
func (a *api) tellSession(ctx context.Context, id, space uuid.UUID) error {
	watches := a.watching.matching(func(watch *watch) bool { return watch.session == id })
	session, err := a.store.Session(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		for _, watch := range watches {
			a.watching.end(watch)
		}
		if space == uuid.Nil {
			return nil
		}
		gone, err := deletedTold(store.KindSession, id)
		if err != nil {
			return err
		}
		for _, watch := range a.watching.matching(func(watch *watch) bool { return watch.session == uuid.Nil && watch.space == space }) {
			a.watching.send(watch, gone)
		}
		return nil
	}
	if err != nil {
		return err
	}
	agent, err := a.store.Agent(ctx, session.AgentID)
	if err != nil {
		return err
	}
	watches = append(watches, a.watching.matching(func(watch *watch) bool {
		return watch.session == uuid.Nil && watch.space == agent.Space
	})...)
	if len(watches) == 0 {
		return nil
	}
	event, err := a.sessionTold(ctx, session)
	if err != nil {
		return err
	}
	for _, watch := range watches {
		if watch.session == uuid.Nil {
			// A space's stream goes on after a session ends.
			event := event
			event.last = false
			a.watching.send(watch, event)
			continue
		}
		a.watching.send(watch, event)
	}
	return nil
}

// tellSpace tells the streams of the space that the space changed, or that
// it is gone, after which they end.
func (a *api) tellSpace(ctx context.Context, id uuid.UUID) error {
	watches := a.watching.matching(func(watch *watch) bool { return watch.session == uuid.Nil && watch.space == id })
	if len(watches) == 0 {
		return nil
	}
	space, err := a.store.Space(ctx, id)
	var event told
	switch {
	case err == nil && space.DeletedAt == nil:
		event = told{name: "space", space: &space}
	case err == nil || errors.Is(err, store.ErrNotFound):
		if event, err = deletedTold(store.KindSpace, id); err != nil {
			return err
		}
		event.last = true
	default:
		return err
	}
	for _, watch := range watches {
		a.watching.send(watch, event)
	}
	return nil
}

// sessionTold returns the event that tells the session as it is, the last
// of its stream if the session has ended.
func (a *api) sessionTold(ctx context.Context, session store.Session) (told, error) {
	shown, err := a.sessionsShown(ctx, session)
	if err != nil {
		return told{}, err
	}
	data, err := json.Marshal(shown[0])
	if err != nil {
		return told{}, err
	}
	return told{name: "session", data: data, last: session.EndedAt != nil}, nil
}
