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
	ID     string
	Prev   string // Previous public sequence in decimal. Empty for automatic IDs.
	Type   string
	Data   string // JSON
	Begins bool   // The writer started a new message or thought.
}

// Recent is how many of the newest events of a session's stream AppendSession
// looks through for the one to replace.
const Recent = 16

// Log keeps the events of turns while clients read them, and carries
// announcements between Supervisors. A session's stream is kept the same way
// as a turn's, under the session's ID. All Supervisors of an installation
// share one log.
type Log interface {
	// CheckWrites checks whether the log accepts leases and stream writes
	// without taking a lease or creating a stream.
	CheckWrites(context.Context) error
	// Publish writes a turn output under its follower's lease, and drops
	// those that the output says need not be kept. Only a new entry extends
	// the lifetime of the stream.
	Publish(ctx context.Context, turnID, follower uuid.UUID, output Output, ttl time.Duration) error
	// AppendSession assigns the next automatic ID and expires the stream
	// in the same operation. With replaces, the event takes the place of the
	// last one of its type if that is among the newest events.
	AppendSession(ctx context.Context, sessionID uuid.UUID, eventType, data string, replaces bool, ttl time.Duration) error
	// Tail returns the last stream ID or Start for an empty stream.
	Tail(ctx context.Context, id uuid.UUID) (string, error)

	// Read returns the events of the turn after the position after, which is
	// Start or an event ID, oldest first. It may return only the first few.
	// If none follow, it waits up to wait for one, and returns none if
	// nothing arrives.
	Read(ctx context.Context, turnID uuid.UUID, after string, wait time.Duration) ([]Event, error)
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
