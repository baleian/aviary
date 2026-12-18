// Package memory implements an in-process events.Log for tests. The
// Supervisors of a test share one Log, as the Supervisors of an installation
// share theirs.
package memory

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
)

// batch is the maximum number of events that Read returns.
const batch = 100

// Log is an event log in memory. Create it with New; the zero value is not
// usable.
type Log struct {
	mu    sync.Mutex
	turns map[uuid.UUID]*turn
	// Automatic IDs keep increasing across expiry without retaining a
	// counter for each deleted stream.
	next     uint64
	waiting  map[uuid.UUID]*readers
	followed map[uuid.UUID]lease
	// watchers holds the callbacks of each channel.
	watchers map[string]map[*func(uuid.UUID)]struct{}
	// kept holds the values that Keep keeps, by their names.
	kept map[string]kept
}

// kept is a value that Keep keeps, until a time.
type kept struct {
	value string
	until time.Time
}

type lease struct {
	follower uuid.UUID
	until    time.Time
}

type turn struct {
	events   []events.Event
	received uint64
	until    time.Time
	expiry   *time.Timer
}

type readers struct {
	added chan struct{}
	count int
}

func New() *Log {
	return &Log{
		turns: map[uuid.UUID]*turn{}, waiting: map[uuid.UUID]*readers{}, followed: map[uuid.UUID]lease{},
		watchers: map[string]map[*func(uuid.UUID)]struct{}{}, kept: map[string]kept{},
	}
}

func (l *Log) Keep(_ context.Context, name, value string, until time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.kept[name] = kept{value: value, until: until}
	return nil
}

func (l *Log) Kept(_ context.Context, name string) (string, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	found, ok := l.kept[name]
	if !ok || !time.Now().Before(found.until) {
		delete(l.kept, name)
		return "", false, nil
	}
	return found.value, true, nil
}

// Close does nothing, since the Supervisors of a test share the log.
func (*Log) Close() {}

// Check the deadline under the lock even if the timer has not run yet.
func (l *Log) current(id uuid.UUID) *turn {
	t := l.turns[id]
	if t != nil && !t.until.IsZero() && !time.Now().Before(t.until) {
		t.expiry.Stop()
		delete(l.turns, id)
		return nil
	}
	return t
}

func (l *Log) of(id uuid.UUID) *turn {
	t := l.current(id)
	if t == nil {
		t = &turn{}
		l.turns[id] = t
	}
	return t
}

func (l *Log) add(id uuid.UUID, t *turn, event events.Event) {
	if event.ID == "" {
		l.next++
		event.ID = events.OutputID(l.next)
	}
	t.events = append(t.events, event)
	if w := l.waiting[id]; w != nil {
		close(w.added)
		delete(l.waiting, id)
	}
}

func (l *Log) Append(_ context.Context, turnID uuid.UUID, eventType, data string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.add(turnID, l.of(turnID), events.Event{Type: eventType, Data: data})
	return nil
}

func (l *Log) Receive(_ context.Context, turnID uuid.UUID, seq uint64, eventType, data string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	held := l.of(turnID)
	switch {
	case seq <= held.received:
		return nil
	case seq > held.received+1:
		return events.ErrGap
	}
	if eventType != "" {
		l.add(turnID, held, events.Event{Type: eventType, Data: data})
	}
	held.received = seq
	return nil
}

func (l *Log) Received(_ context.Context, turnID uuid.UUID) (uint64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if held := l.current(turnID); held != nil {
		return held.received, nil
	}
	return 0, nil
}

// Both the automatic IDs and output IDs here have a single suffix digit.
func before(a, b string) bool {
	return len(a) < len(b) || len(a) == len(b) && a < b
}

func (l *Log) Read(ctx context.Context, id uuid.UUID, after string, wait time.Duration) ([]events.Event, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	var timeout <-chan time.Time
	for {
		if t := l.current(id); t != nil {
			i := sort.Search(len(t.events), func(i int) bool { return before(after, t.events[i].ID) })
			if i < len(t.events) {
				return append([]events.Event(nil), t.events[i:min(len(t.events), i+batch)]...), nil
			}
		}
		if wait <= 0 {
			return nil, nil
		}
		if timeout == nil {
			timeout = time.After(wait)
		}
		w := l.waiting[id]
		if w == nil {
			w = &readers{added: make(chan struct{})}
			l.waiting[id] = w
		}
		w.count++
		l.mu.Unlock()
		var done bool
		select {
		case <-w.added:
		case <-timeout:
			done = true
		case <-ctx.Done():
			done = true
		}
		l.mu.Lock()
		w.count--
		if w.count == 0 && l.waiting[id] == w {
			delete(l.waiting, id)
		}
		if done {
			return nil, ctx.Err()
		}
	}
}

func (l *Log) Expire(_ context.Context, id uuid.UUID, after time.Duration) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t := l.current(id); t != nil {
		if after <= 0 {
			if t.expiry != nil {
				t.expiry.Stop()
			}
			delete(l.turns, id)
		} else {
			l.expire(id, t, after)
		}
	}
	return nil
}

func (l *Log) expire(id uuid.UUID, t *turn, ttl time.Duration) {
	t.until = time.Now().Add(ttl)
	if t.expiry != nil {
		t.expiry.Reset(ttl)
		return
	}
	t.expiry = time.AfterFunc(ttl, func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		// Reset can race a callback already waiting for the lock.
		if l.turns[id] == t && !time.Now().Before(t.until) {
			delete(l.turns, id)
		}
	})
}

func (l *Log) Follow(_ context.Context, turnID, follower uuid.UUID, length time.Duration) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	if held, found := l.followed[turnID]; found && held.follower != follower && held.until.After(now) {
		return false, nil
	}
	l.followed[turnID] = lease{follower: follower, until: now.Add(length)}
	return true, nil
}

func (l *Log) Renew(_ context.Context, turnID, follower uuid.UUID, length time.Duration) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	held := l.followed[turnID]
	if held.follower != follower || !held.until.After(now) {
		return false, nil
	}
	l.followed[turnID] = lease{follower: follower, until: now.Add(length)}
	return true, nil
}

func (l *Log) Leave(_ context.Context, turnID, follower uuid.UUID) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.followed[turnID].follower == follower {
		delete(l.followed, turnID)
	}
	return nil
}

func (l *Log) Announce(_ context.Context, channel string, id uuid.UUID) error {
	l.mu.Lock()
	watching := make([]*func(uuid.UUID), 0, len(l.watchers[channel]))
	for watcher := range l.watchers[channel] {
		watching = append(watching, watcher)
	}
	l.mu.Unlock()
	for _, watcher := range watching {
		(*watcher)(id)
	}
	return nil
}

func (l *Log) Watch(ctx context.Context, channel string, announced func(id uuid.UUID)) {
	l.mu.Lock()
	if l.watchers[channel] == nil {
		l.watchers[channel] = map[*func(uuid.UUID)]struct{}{}
	}
	l.watchers[channel][&announced] = struct{}{}
	l.mu.Unlock()
	<-ctx.Done()
	l.mu.Lock()
	delete(l.watchers[channel], &announced)
	l.mu.Unlock()
}
