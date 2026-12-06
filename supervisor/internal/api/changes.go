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
// ends after an event that is last.
type told struct {
	name string
	data []byte
	last bool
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

	mu      sync.Mutex
	watches map[*watch]struct{}
	// changed are the changes that are not told yet.
	changed map[change]struct{}
	// lost is set when changes may have been missed.
	lost bool
}

// watch is what a stream watches: a session. Its events are closed when the
// stream is to end, as when its client falls behind.
type watch struct {
	session uuid.UUID
	events  chan told
}

func newWatching() *watching {
	return &watching{wake: make(chan struct{}, 1), watches: map[*watch]struct{}{}, changed: map[change]struct{}{}}
}

// add begins a watch of the session.
func (w *watching) add(session uuid.UUID) *watch {
	added := &watch{session: session, events: make(chan told, behind)}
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

// of returns the watches of the session.
func (w *watching) of(session uuid.UUID) []*watch {
	w.mu.Lock()
	defer w.mu.Unlock()
	var of []*watch
	for watch := range w.watches {
		if watch.session == session {
			of = append(of, watch)
		}
	}
	return of
}

// note notes the change, to be told. Without watches, it is dropped.
func (w *watching) note(c store.Change) {
	w.mu.Lock()
	watched := len(w.watches) > 0
	if watched {
		w.changed[change{c.Kind, c.ID}] = struct{}{}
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

// take returns the changes noted since the last take, and whether changes
// may have been missed meanwhile.
func (w *watching) take() ([]change, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	taken, lost := slices.Collect(maps.Keys(w.changed)), w.lost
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
	go a.store.WatchChanges(ctx, a.watching.note, a.watching.lose)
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
		for _, c := range changed {
			// A client sees a change that is not told when its stream ends
			// and it reads anew.
			if err := a.tellChange(ctx, c); err != nil && ctx.Err() == nil {
				slog.ErrorContext(ctx, "tell a change", "kind", c.kind, "id", c.id, "error", err)
			}
		}
	}
}

// tellChange reads what changed, once, and tells it to the streams that
// watch it.
func (a *api) tellChange(ctx context.Context, c change) error {
	if c.kind != store.KindSession {
		return nil
	}
	watches := a.watching.of(c.id)
	if len(watches) == 0 {
		return nil
	}
	session, err := a.store.Session(ctx, c.id)
	if errors.Is(err, store.ErrNotFound) {
		for _, watch := range watches {
			a.watching.end(watch)
		}
		return nil
	}
	if err != nil {
		return err
	}
	event, err := a.sessionTold(ctx, session)
	if err != nil {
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
