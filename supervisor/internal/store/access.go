package store

import (
	"context"
	"time"

	"github.com/google/uuid"

	"aviary/supervisor/internal/capacity"
)

type source struct {
	person  Person
	sandbox uuid.UUID
}

// External traffic shares the pool with lease renewal, handoff and final
// writes. Count a unit of work only while it can use the database, never
// across a subscription or while waiting for a response budget.
type access struct {
	ordinary, external *capacity.Limit[source]
}

func newAccess(n int64) access {
	external := max(1, n-1)
	ordinary := max(1, n-2)
	return access{
		ordinary: capacity.New[source](ordinary, max(1, ordinary-1), accessLine),
		external: capacity.New[source](external, max(1, external-1), accessLine),
	}
}

// A burst is late instead of refused: when a Supervisor is replaced, every
// open stream reads its turn at the same time, and every window its lists.
const (
	accessLine = 1024
	accessWait = 2 * time.Second
)

// Request reserves one concurrent database operation. Only short checks
// and actions on existing tasks may use the control reserve.
func (s *Store) Request(ctx context.Context, who Person, control bool) (func(), error) {
	return s.access.acquire(ctx, source{person: who}, control)
}

// SandboxRequest bounds work before the running turn's sender is known.
func (s *Store) SandboxRequest(ctx context.Context, session uuid.UUID) (func(), error) {
	return s.access.acquire(ctx, source{sandbox: session}, false)
}

func (a access) acquire(ctx context.Context, who source, control bool) (func(), error) {
	if control {
		return a.external.Acquire(ctx, who, 1, accessWait)
	}
	ordinary, err := a.ordinary.Acquire(ctx, who, 1, accessWait)
	if err != nil {
		return nil, err
	}
	external, err := a.external.Acquire(ctx, who, 1, accessWait)
	if err != nil {
		ordinary()
		return nil, err
	}
	return func() { external(); ordinary() }, nil
}
