// Package capacity bounds concurrent work and the queue ahead of it.
package capacity

import (
	"context"
	"errors"
	"math"
	"slices"
	"sync"
	"time"
)

var ErrBusy = errors.New("capacity unavailable")

// Forever is how long a caller waits that is not to be refused, however long
// the queue is. Something else has to bound how many such callers there are.
const Forever time.Duration = math.MaxInt64

// A Limit charges a cost against both the shared budget and the caller's
// share. A zero key denotes an installation without caller identities.
type Limit[K comparable] struct {
	total, share, waiting int64
	mu                    sync.Mutex
	used                  int64
	by                    map[K]int64
	queue                 []*waiter[K]
}

type waiter[K comparable] struct {
	who   K
	cost  int64
	since time.Time
	ready chan struct{}
}

func New[K comparable](total, share, waiting int64) *Limit[K] {
	return &Limit[K]{total: total, share: share, waiting: waiting, by: make(map[K]int64)}
}

func (l *Limit[K]) take(who K, cost int64) bool {
	var zero K
	if cost > l.total-l.used || who != zero && cost > l.share-l.by[who] {
		return false
	}
	l.used += cost
	l.by[who] += cost
	return true
}

func (l *Limit[K]) canWait(who K) bool {
	if int64(len(l.queue)) >= l.waiting {
		return false
	}
	var zero K
	if who != zero {
		var count int64
		for _, w := range l.queue {
			if w.who == who {
				count++
			}
		}
		if count >= (l.waiting+1)/2 {
			return false
		}
	}
	return true
}

// Acquire returns a release function on success. Waiters that cannot fit
// their caller's share do not block another caller.
func (l *Limit[K]) Acquire(ctx context.Context, who K, cost int64, wait time.Duration) (func(), error) {
	return l.AcquireSince(ctx, who, cost, wait, time.Now())
}

// AcquireSince is like Acquire, for a caller that queues as if it had come at
// that time.
func (l *Limit[K]) AcquireSince(ctx context.Context, who K, cost int64, wait time.Duration, since time.Time) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	release := func() { l.release(who, cost) }
	l.mu.Lock()
	if l.take(who, cost) {
		l.mu.Unlock()
		return release, nil
	}
	if wait <= 0 || wait != Forever && !l.canWait(who) {
		l.mu.Unlock()
		return nil, ErrBusy
	}
	w := &waiter[K]{who, cost, since, make(chan struct{})}
	at := len(l.queue)
	for at > 0 && l.queue[at-1].since.After(since) {
		at--
	}
	l.queue = slices.Insert(l.queue, at, w)
	l.mu.Unlock()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	case <-w.ready:
		if ctx.Err() == nil {
			return release, nil
		}
	}
	l.mu.Lock()
	for i, v := range l.queue {
		if v == w {
			l.queue = slices.Delete(l.queue, i, i+1)
			break
		}
	}
	l.mu.Unlock()
	select {
	case <-w.ready:
		release()
	default:
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, ErrBusy
}

func (l *Limit[K]) release(who K, cost int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.used -= cost
	l.by[who] -= cost
	if l.by[who] == 0 {
		delete(l.by, who)
	}
	left := l.queue[:0]
	for _, w := range l.queue {
		if l.take(w.who, w.cost) {
			close(w.ready)
		} else {
			left = append(left, w)
		}
	}
	clear(l.queue[len(left):])
	l.queue = left
}
