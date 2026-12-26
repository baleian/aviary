// Package resp implements an events.Log on a server that speaks RESP and
// supports streams, Lua scripts and pub/sub, such as Valkey or Redis.
//
// The URL of such a log has the scheme valkey or redis, or valkeys or rediss
// for TLS:
//
//	valkey://user:password@host:6379
package resp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/valkey-io/valkey-go"

	"aviary/supervisor/internal/events"
)

// start is the position before the first entry of a stream.
const start = "0-0"

// The maximum number of events that one read returns: waitBatch when it
// waits for new events, and readBatch when it reads existing ones.
const (
	waitBatch = 100
	readBatch = 1000
)

// follow grants the lease on the turn to ARGV[1] for ARGV[2] milliseconds,
// unless another follower holds it.
var follow = valkey.NewLuaScript(`
local follower = redis.call('GET', KEYS[1])
if follower and follower ~= ARGV[1] then return 0 end
redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
return 1
`)

// renew extends a lease only while ARGV[1] holds it.
var renew = valkey.NewLuaScript(`
if redis.call('GET', KEYS[1]) ~= ARGV[1] then return 0 end
return redis.call('PEXPIRE', KEYS[1], ARGV[2])
`)

// leave releases the lease if ARGV[1] holds it.
var leave = valkey.NewLuaScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then redis.call('DEL', KEYS[1]) end
return 1
`)

// Open connects to the log at address. Errors do not include the address,
// which may contain a password.
func Open(address string) (events.Log, error) {
	options, err := valkey.ParseURL(address)
	if err != nil {
		// url.Error quotes the URL, password included.
		var quoting *url.Error
		if errors.As(err, &quoting) {
			err = quoting.Err
		}
		return nil, fmt.Errorf("parse URL: %w", err)
	}
	// Client-side caching is not used, and not every managed server
	// supports it.
	options.DisableCache = true
	// Fail at once instead of retrying while the server is unreachable, so
	// that the caller can report the error.
	options.DisableRetry = true
	client, err := valkey.NewClient(options)
	if err != nil {
		return nil, err
	}
	// The buffers of a connection take a megabyte otherwise.
	options.ReadBufferEachConn, options.WriteBufferEachConn, options.RingScaleEachConn = 16<<10, 4<<10, 4
	options.BlockingPoolCleanup = time.Minute
	waiting, err := valkey.NewClient(options)
	if err != nil {
		client.Close()
		return nil, err
	}
	return &log{client: client, waiting: waiting}, nil
}

type log struct {
	client valkey.Client
	// waiting has the reads that wait for events. Each of them takes a
	// connection for itself, and there is one for every stream that is open.
	waiting valkey.Client
}

func (l *log) Close() {
	l.waiting.Close()
	l.client.Close()
}

// PING can succeed on a read-only or full server. Exercise the same
// commands as a lease and an append. XX and NOMKSTREAM keep the keys
// absent, including when a later command is denied.
var checkWrites = valkey.NewLuaScript(`
if redis.call('GET', KEYS[2]) or redis.call('TYPE', KEYS[1]).ok ~= 'none' then
    return redis.error_reply('probe keys in use')
end
redis.call('SET', KEYS[2], 'check', 'XX', 'PX', 1)
redis.call('PEXPIRE', KEYS[2], 1)
redis.call('XADD', KEYS[1], 'NOMKSTREAM', '*', 'type', 'check')
redis.call('XDEL', KEYS[1], '0-1')
redis.call('PEXPIRE', KEYS[1], 1)
return 1
`)

func (l *log) CheckWrites(ctx context.Context) error {
	id := uuid.New()
	return checkWrites.Exec(ctx, l.client, []string{key(id), followerKey(id)}, nil).Error()
}

func (l *log) Read(ctx context.Context, turnID uuid.UUID, after string, wait time.Duration) ([]events.Event, error) {
	if after == events.Start {
		after = start
	}
	var entries []valkey.XRangeEntry
	if wait > 0 {
		// BLOCK counts whole milliseconds, and BLOCK 0 blocks indefinitely.
		block := max(wait.Milliseconds(), 1)
		streams, err := l.waiting.Do(ctx, l.waiting.B().Xread().Count(waitBatch).Block(block).
			Streams().Key(key(turnID)).Id(after).Build()).AsXRead()
		if err != nil && !valkey.IsValkeyNil(err) {
			return nil, err
		}
		entries = streams[key(turnID)]
	} else {
		// XREAD with BLOCK 0 would block indefinitely.
		var err error
		entries, err = l.client.Do(ctx, l.client.B().Xrange().Key(key(turnID)).Start("("+after).End("+").
			Count(readBatch).Build()).AsXRange()
		if err != nil {
			return nil, err
		}
	}
	return batchOf(entries), nil
}

func batchOf(entries []valkey.XRangeEntry) []events.Event {
	batch := make([]events.Event, len(entries))
	for i, entry := range entries {
		batch[i] = events.Event{ID: entry.ID, Prev: entry.FieldValues["prev"], Type: entry.FieldValues["type"], Data: entry.FieldValues["data"], Begins: entry.FieldValues["begins"] == "1"}
	}
	return batch
}

func (l *log) Follow(ctx context.Context, turnID, follower uuid.UUID, lease time.Duration) (bool, error) {
	return l.lease(ctx, follow, turnID, follower, lease)
}

func (l *log) Renew(ctx context.Context, turnID, follower uuid.UUID, lease time.Duration) (bool, error) {
	return l.lease(ctx, renew, turnID, follower, lease)
}

func (l *log) lease(ctx context.Context, script *valkey.Lua, turnID, follower uuid.UUID, lease time.Duration) (bool, error) {
	// PX requires a positive number of milliseconds.
	milliseconds := max(lease.Milliseconds(), 1)
	given, err := script.Exec(ctx, l.client, []string{followerKey(turnID)},
		[]string{follower.String(), strconv.FormatInt(milliseconds, 10)}).AsInt64()
	return given == 1, err
}

func (l *log) Leave(ctx context.Context, turnID, follower uuid.UUID) error {
	return leave.Exec(ctx, l.client, []string{followerKey(turnID)}, []string{follower.String()}).Error()
}

func (l *log) Announce(ctx context.Context, channel string, id uuid.UUID) error {
	return l.client.Do(ctx, l.client.B().Publish().Channel(channel).Message(id.String()).Build()).Error()
}

func (l *log) Watch(ctx context.Context, channel string, announced func(id uuid.UUID)) {
	for ctx.Err() == nil {
		err := l.client.Receive(ctx, l.client.B().Subscribe().Channel(channel).Build(),
			func(message valkey.PubSubMessage) {
				if id, err := uuid.Parse(message.Message); err == nil {
					announced(id)
				}
			})
		if ctx.Err() != nil {
			return
		}
		slog.WarnContext(ctx, "watch announcements", "channel", channel, "error", err)
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
		}
	}
}

func (l *log) Keep(ctx context.Context, name, value string, until time.Time) error {
	if !until.After(time.Now()) {
		return l.client.Do(ctx, l.client.B().Del().Key(keptKey(name)).Build()).Error()
	}
	return l.client.Do(ctx, l.client.B().Set().Key(keptKey(name)).Value(value).PxatMillisecondsTimestamp(until.UnixMilli()).Build()).Error()
}

func (l *log) Kept(ctx context.Context, name string) (string, bool, error) {
	value, err := l.client.Do(ctx, l.client.B().Get().Key(keptKey(name)).Build()).ToString()
	if valkey.IsValkeyNil(err) {
		return "", false, nil
	}
	return value, err == nil, err
}

// keptKey returns the key of a value that Keep keeps.
func keptKey(name string) string {
	return "kept:" + name
}

// key returns the key of the turn's stream.
func key(turnID uuid.UUID) string {
	return "turn:" + turnID.String()
}

// followerKey returns the key that holds the turn's follower for the
// duration of its lease.
func followerKey(turnID uuid.UUID) string {
	return "{turn:" + turnID.String() + "}:follower"
}
