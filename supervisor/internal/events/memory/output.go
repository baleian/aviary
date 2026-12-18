package memory

import (
	"context"
	"sort"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/events"
)

func (l *Log) Publish(_ context.Context, id, follower uuid.UUID, output events.Output, ttl time.Duration) error {
	e, err := output.Event()
	if err != nil {
		return err
	}
	if ttl < time.Millisecond {
		return events.ErrTTL
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	held := l.followed[id]
	if follower == uuid.Nil || held.follower != follower || !held.until.After(time.Now()) {
		return events.ErrLeaseLost
	}
	t := l.current(id)
	if t != nil && t.expiry == nil {
		return events.ErrPersistent
	}
	if t == nil || len(t.events) == 0 {
		if output.Prev != 0 && !output.PrevSaved {
			return events.ErrGap
		}
		t = l.of(id)
	} else {
		last := t.events[len(t.events)-1]
		if !before(last.ID, e.ID) {
			i := sort.Search(len(t.events), func(i int) bool { return !before(t.events[i].ID, e.ID) })
			if t.events[i].ID != e.ID {
				return events.ErrGap
			}
			if t.events[i] != e {
				return events.ErrConflict
			}
			return nil
		}
		prev := events.OutputID(output.Prev)
		bridged := output.PrevSaved && before(last.ID, prev)
		if events.IsLast(last.Type) || last.ID != prev && !bridged {
			return events.ErrGap
		}
	}
	l.add(id, t, e)
	l.expire(id, t, ttl.Truncate(time.Millisecond))
	return nil
}

func (l *Log) AppendSession(_ context.Context, id uuid.UUID, eventType, data string, ttl time.Duration) error {
	if ttl < time.Millisecond {
		return events.ErrTTL
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	t := l.current(id)
	if t == nil {
		t = l.of(id)
	} else if t.expiry == nil {
		return events.ErrPersistent
	}
	l.add(id, t, events.Event{Type: eventType, Data: data})
	l.expire(id, t, ttl.Truncate(time.Millisecond))
	return nil
}

func (l *Log) Tail(_ context.Context, id uuid.UUID) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if t := l.current(id); t != nil && len(t.events) > 0 {
		return t.events[len(t.events)-1].ID, nil
	}
	return events.Start, nil
}
