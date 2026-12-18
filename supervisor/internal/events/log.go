package events

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

// Start is the position before a turn's first event.
const Start = ""

// ErrGap is returned for a runner message whose predecessor is not recorded.
var ErrGap = errors.New("previous message is not recorded")

// Event is an event of a turn. IDs order the events of a turn, and a reader
// resumes after an ID.
type Event struct {
	ID   string
	Prev string // Previous public sequence in decimal. Empty for automatic IDs.
	Type string
	Data string // JSON
}

// Log keeps the events of turns while clients read them, and carries
// announcements between Supervisors. A session's stream is kept the same way
// as a turn's, under the session's ID. All Supervisors of an installation
// share one log.
type Log interface {
	// Publish writes a turn output under its follower's lease. Only a new
	// entry extends the lifetime of the stream.
	Publish(ctx context.Context, turnID, follower uuid.UUID, output Output, ttl time.Duration) error
	// AppendSession assigns the next automatic ID and expires the stream
	// in the same operation.
	AppendSession(ctx context.Context, sessionID uuid.UUID, eventType, data string, ttl time.Duration) error
	// Tail returns the last stream ID or Start for an empty stream.
	Tail(ctx context.Context, id uuid.UUID) (string, error)

	// Append appends an event to the turn's events.
	Append(ctx context.Context, turnID uuid.UUID, eventType, data string) error
	// Receive atomically records message seq of the turn's runner and, if
	// eventType is not empty, appends its event. Sequence numbers start at 1.
	// A message that is already recorded is ignored, even when several
	// Supervisors receive it at once, and one that does not follow the last
	// recorded one returns ErrGap.
	Receive(ctx context.Context, turnID uuid.UUID, seq uint64, eventType, data string) error
	// Received returns the sequence number of the last recorded message of
	// the turn's runner, or 0 if there is none.
	Received(ctx context.Context, turnID uuid.UUID) (uint64, error)
	// Read returns the events of the turn after the position after, which is
	// Start or an event ID, oldest first. It may return only the first few.
	// If none follow, it waits up to wait for one, and returns none if
	// nothing arrives.
	Read(ctx context.Context, turnID uuid.UUID, after string, wait time.Duration) ([]Event, error)
	// Expire deletes the turn's data from the log after the given duration,
	// or at once if it is zero.
	Expire(ctx context.Context, turnID uuid.UUID, after time.Duration) error
	// Follow grants follower the lease on the turn for the given duration,
	// and reports whether it did. It grants the lease if no one holds it, or
	// renews it if follower does. While a lease is held, no other follower
	// gets it, even when several ask at once.
	Follow(ctx context.Context, turnID, follower uuid.UUID, lease time.Duration) (bool, error)
	// Renew extends an existing lease only if follower still holds it.
	// A delayed renewal must not reclaim a turn after Leave.
	Renew(ctx context.Context, turnID, follower uuid.UUID, lease time.Duration) (bool, error)
	// Leave releases follower's lease on the turn, so that the next follower
	// that asks gets it at once. It does nothing if follower does not hold
	// the lease.
	Leave(ctx context.Context, turnID, follower uuid.UUID) error
	// Announce announces the ID of a turn to the watchers of channel.
	Announce(ctx context.Context, channel string, id uuid.UUID) error
	// Watch calls announced for every ID announced on channel, until ctx is
	// done. It may miss announcements while the log is unreachable, and
	// resumes when it is reachable again.
	Watch(ctx context.Context, channel string, announced func(id uuid.UUID))
	// Keep keeps the value under the name until the time, in place of what
	// the name held. Past the time, the name holds nothing.
	Keep(ctx context.Context, name, value string, until time.Time) error
	// Kept returns the value that the name holds, and false if it holds none.
	Kept(ctx context.Context, name string) (string, bool, error)
	// Close closes the connection to the log.
	Close()
}
