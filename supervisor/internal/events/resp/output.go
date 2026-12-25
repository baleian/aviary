package resp

import (
	"context"
	"slices"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/valkey-io/valkey-go"

	"aviary/supervisor/internal/events"
)

// Sessions get automatic IDs. Turn outputs additionally require a lease
// and a link to the preceding output. Compare decimal strings because Lua
// numbers cannot distinguish adjacent sequence numbers above 2^53.
var publish = valkey.NewLuaScript(`
local ttl, kind, data = ARGV[1], ARGV[2], ARGV[3]
local writer, id, prev, saved = ARGV[4], ARGV[5], ARGV[6], ARGV[7]
local begins, keep = ARGV[8], ARGV[9]
local replaces, recent = ARGV[4], ARGV[5]
local stream = KEYS[1]
if KEYS[2] and redis.call('GET', KEYS[2]) ~= writer then return -1 end
local t = redis.call('TYPE', stream).ok
if t ~= 'none' and t ~= 'stream' then return redis.error_reply('expected stream') end
if t == 'stream' and redis.call('PTTL', stream) == -1 then return -4 end

local function canAppend()
    local tail = redis.call('XREVRANGE', stream, '+', '-', 'COUNT', 1)[1]
    if not tail then return prev == '0' or saved == '1' end
    if tail[1] == prev .. '-0' then return true end
    if saved ~= '1' or tail[1]:sub(-2) ~= '-0' then return false end
    local last = tail[1]:sub(1, -3)
    return #last < #prev or (#last == #prev and last < prev)
end

if KEYS[2] and not canAppend() then
    local prior = redis.call('XRANGE', stream, id, id)[1]
    if not prior then return -2 end
    local fields = prior[2]
    if fields[2] ~= kind or fields[4] ~= data or fields[6] ~= prev or (fields[8] or '0') ~= begins then return -3 end
    return 0
end

-- Scripts do not roll back a successful XADD if the next command fails.
if redis.acl_check_cmd and not redis.acl_check_cmd('PEXPIRE', stream, ttl) then
    return redis.error_reply('cannot expire stream')
end
local old
if KEYS[2] then
    if begins == '1' then
        redis.call('XADD', stream, 'MINID', '~', keep, id, 'type', kind, 'data', data, 'prev', prev, 'begins', begins)
    else
        redis.call('XADD', stream, 'MINID', '~', keep, id, 'type', kind, 'data', data, 'prev', prev)
    end
else
    if replaces == '1' then
        for _, entry in ipairs(redis.call('XREVRANGE', stream, '+', '-', 'COUNT', recent)) do
            if entry[2][2] == kind then old = entry[1] break end
        end
    end
    redis.call('XADD', stream, '*', 'type', kind, 'data', data)
end
redis.call('PEXPIRE', stream, ttl)
if old then redis.call('XDEL', stream, old) end
return 1
`)

func (l *log) Publish(ctx context.Context, turnID, follower uuid.UUID, output events.Output, ttl time.Duration) error {
	if follower == uuid.Nil {
		return events.ErrLeaseLost
	}
	e, err := output.Event()
	if err != nil {
		return err
	}
	saved := "0"
	if output.PrevSaved {
		saved = "1"
	}
	begins := "0"
	if e.Begins {
		begins = "1"
	}
	return l.write(ctx, []string{key(turnID), followerKey(turnID)}, ttl, e.Type, e.Data, follower.String(), e.ID, e.Prev, saved, begins, events.OutputID(output.Keep))
}

func (l *log) AppendSession(ctx context.Context, id uuid.UUID, eventType, data string, replaces bool, ttl time.Duration) error {
	taken := "0"
	if replaces {
		taken = "1"
	}
	return l.write(ctx, []string{key(id)}, ttl, eventType, data, taken, strconv.Itoa(events.Recent))
}

func (l *log) write(ctx context.Context, keys []string, ttl time.Duration, args ...string) error {
	if ttl < time.Millisecond {
		return events.ErrTTL
	}
	args = append([]string{strconv.FormatInt(ttl.Milliseconds(), 10)}, args...)
	code, err := publish.Exec(ctx, l.client, keys, args).AsInt64()
	if err != nil {
		return err
	}
	switch code {
	case -1:
		return events.ErrLeaseLost
	case -2:
		return events.ErrGap
	case -3:
		return events.ErrConflict
	case -4:
		return events.ErrPersistent
	}
	return nil
}

// Return only the ID across the network, even for a large final entry.
var tail = valkey.NewLuaScript(`
local last = redis.call('XREVRANGE', KEYS[1], '+', '-', 'COUNT', 1)[1]
return last and last[1] or ''
`)

func (l *log) Tail(ctx context.Context, id uuid.UUID) (string, error) {
	return tail.Exec(ctx, l.client, []string{key(id)}, nil).ToString()
}

// Each script touches one key so a pipeline can span cluster slots.
// Return just the bound for long suffixes to limit the combined reply.
var recent = valkey.NewLuaScriptNoSha(`
local rows = redis.call('XREVRANGE', KEYS[1], '+', '(' .. ARGV[1], 'COUNT', 257)
if #rows == 0 then return {'', {}} end
local last = rows[1][1]
if #rows > 256 then return {last, {}} end
local left = tonumber(ARGV[2])
for _, row in ipairs(rows) do
    left = left - #row[2][4]
    if left < 0 then return {last, {}} end
end
return {last, rows}
`)

func (l *log) ReadTails(ctx context.Context, after map[uuid.UUID]uint64, maxBytes int) (map[uuid.UUID]events.Tail, error) {
	ids := make([]uuid.UUID, 0, len(after))
	reads := make([]valkey.LuaExec, 0, len(after))
	limit := strconv.Itoa(maxBytes)
	for id, seq := range after {
		ids = append(ids, id)
		reads = append(reads, valkey.LuaExec{Keys: []string{key(id)}, Args: []string{events.OutputID(seq), limit}})
	}
	tails := make(map[uuid.UUID]events.Tail, len(ids))
	for i, result := range recent.ExecMulti(ctx, l.client, reads...) {
		pair, err := result.ToArray()
		if err != nil {
			return nil, err
		}
		last, err := pair[0].ToString()
		if err != nil {
			return nil, err
		}
		suffix, err := events.ParseTail(last)
		if err != nil {
			return nil, err
		}
		entries, err := pair[1].AsXRange()
		if err != nil {
			return nil, err
		}
		slices.Reverse(entries)
		suffix.Events = batchOf(entries)
		tails[ids[i]] = suffix
	}
	return tails, nil
}
