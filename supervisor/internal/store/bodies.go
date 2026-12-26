package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"aviary/supervisor/internal/store/internal/db"
	"aviary/supervisor/internal/turnrecord"
)

// The database keeps a body in segments. A piece of it can begin and end at
// any byte, so a segment can be shorter than this.
const segmentBytes = 64 << 10

// ErrBodyGone means that the item no longer has the value, or that there is
// not as much of it.
var ErrBodyGone = errors.New("the body is no longer available")

// The two tables of bodies have the same columns. owned selects the rows of
// one owner, whose keys come after the arguments of a read.
type bodyTable struct{ name, owned string }

var (
	turnBodies    = bodyTable{"turn_bodies", "owner = $4"}
	sessionBodies = bodyTable{"session_bodies", "session_id = $4 and owner = $5"}
)

// segments are the rows of the parts of bodies that a save adds.
type segments struct {
	names   []string
	offsets []int64
	bodies  [][]byte
	digests [][]byte
}

func (s *segments) add(pieces ...turnrecord.Body) {
	for _, piece := range pieces {
		at := piece.Start
		for data := piece.Data; len(data) > 0; {
			part := data[:min(segmentBytes, len(data))]
			s.names = append(s.names, piece.ID)
			s.offsets = append(s.offsets, at)
			s.bodies = append(s.bodies, part)
			s.digests = append(s.digests, segmentDigest(piece.ID, at, part))
			at, data = at+int64(len(part)), data[len(part):]
		}
	}
}

// Bind each segment to its body and position as well as its bytes.
func segmentDigest(id string, at int64, data []byte) []byte {
	h := sha256.New()
	var pos [8]byte
	binary.BigEndian.PutUint64(pos[:], uint64(at))
	h.Write(pos[:])
	h.Write([]byte(id))
	h.Write([]byte{0})
	h.Write(data)
	return h.Sum(nil)
}

// read returns the bytes of a body from start to end. The caller must
// authorize access to the owner before every read.
func (t bodyTable) read(ctx context.Context, conn db.DBTX, id string, start, end int64, owner ...any) ([]byte, error) {
	if start < 0 || start >= end {
		return nil, ErrBodyGone
	}
	rows, err := conn.Query(ctx, `select start_byte, data, digest from `+t.name+`
		where `+t.owned+` and body = $1 and start_byte < $3 and start_byte >= coalesce((
			select max(start_byte) from `+t.name+` where `+t.owned+` and body = $1 and start_byte <= $2), 0)
		order by start_byte`, append([]any{id, start, end}, owner...)...)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, min(end-start, 8<<20))
	var at int64
	var data, digest pgtype.DriverBytes
	if _, err := pgx.ForEachRow(rows, []any{&at, &data, &digest}, func() error {
		next := start + int64(len(out))
		if at > next || !bytes.Equal(segmentDigest(id, at, data), digest) {
			return turnrecord.ErrConflict
		}
		if from := next - at; from < int64(len(data)) {
			out = append(out, data[from:min(int64(len(data)), end-at)]...)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if int64(len(out)) != end-start {
		return nil, ErrBodyGone
	}
	return out, nil
}

// The parts of a turn that are not items have names in place of numbers.
const (
	MessageBody        = "message"
	FailureMessageBody = "failure.message"
	FailureDataBody    = "failure.data"
)

// TurnBody reads a part of a body of the turn, which the caller knows to have
// end bytes in all. The caller must authorize access to the turn before every
// read.
func (s *Store) TurnBody(ctx context.Context, turn uuid.UUID, id string, size, start, end int64) ([]byte, error) {
	switch id {
	case MessageBody, FailureMessageBody, FailureDataBody:
	default:
		return turnBodies.read(ctx, s.pool, id, start, end, turn)
	}
	// Keep the conversion below OFFSET so the length check and the slice
	// use the same bytes. Inlining this subquery converts the whole JSON twice.
	var data []byte
	err := s.pool.QueryRow(ctx, `
 select substring(convert_to(value,'UTF8') from $4::integer for $5::integer)
 from (
   select case $2::text when 'message' then m.message::text when 'failure.message' then t.failure_message
                 else t.failure_data::text end as value
   from turns t left join turn_messages m on t.id=m.turn_id
   where t.id=$1 offset 0
 ) f where octet_length(value)=$3`, turn, id, size, start+1, end-start).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && int64(len(data)) != end-start {
		return nil, ErrBodyGone
	}
	return data, err
}

// WorkBody reads a part of a body that events of the stream name.
func (s *Store) WorkBody(ctx context.Context, session, stream uuid.UUID, id string, start, end int64) ([]byte, error) {
	return sessionBodies.read(ctx, s.pool, id, start, end, session, stream)
}
