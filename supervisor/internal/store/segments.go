package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"math"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store/internal/db"
	"aviary/supervisor/internal/turnrecord"
)

//go:embed items.sql
var listItems string

// listStored lists what a writer reads of a turn: the head and the manifest of
// each item, and of the bodies only those that it goes on with. These are the
// messages of the surfaces, and the last item's if that is a text.
//
//go:embed stored.sql
var listStored string

type storedItem struct {
	turn      uuid.UUID
	seq       int
	kind      string
	header    []byte
	messageID string
	versions  map[string]fieldVersion
	fields    map[string]turnrecord.Field
	prefix    prefix
}

func (i *storedItem) change() turnrecord.Change {
	return turnrecord.Change{Seq: i.seq, MessageID: i.messageID, Header: i.header, Fields: i.fields}
}

func (i *storedItem) item() (turnrecord.Item, error) {
	return turnrecord.Assemble(i.seq, i.messageID, i.header, i.fields)
}

// stored tells what the database has in each field.
func (i *storedItem) stored() map[string]turnrecord.Stored {
	fields := make(map[string]turnrecord.Stored, len(i.versions))
	for name, v := range i.versions {
		f := turnrecord.Stored{Format: v.Format, End: v.End}
		copy(f.Digest[:], v.Digest)
		fields[name] = f
	}
	return fields
}

func readItems(ctx context.Context, conn db.DBTX, ids []uuid.UUID, only int32, consume func(storedItem) error) error {
	if len(ids) == 0 {
		return nil
	}
	rows, err := conn.Query(ctx, listItems, ids, only)
	if err != nil {
		return err
	}
	return scanItems(rows, true, only == 0, consume)
}

// readStored is readItems for the turn's writer. It hashes the text that goes
// on without holding it.
func readStored(ctx context.Context, conn db.DBTX, id uuid.UUID, consume func(storedItem) error) error {
	rows, err := conn.Query(ctx, listStored, id)
	if err != nil {
		return err
	}
	return scanItems(rows, false, true, consume)
}

// Read the manifest first, then verify each field in order. A missing
// final segment is a conflict even if every preceding offset matches.
func scanItems(rows pgx.Rows, whole, contiguous bool, consume func(storedItem) error) error {
	var turn pgtype.UUID
	var seq int32
	var header, manifest []byte
	var body, digest pgtype.DriverBytes
	var messageID, name string
	var generation, at int64
	var current storedItem
	var h hash.Hash
	var field string
	// How much of each field was read, and the beginning of the last one.
	var ends map[string]int64
	var head []byte
	finish := func(last bool) error {
		if current.seq == 0 {
			return nil
		}
		for key, v := range current.versions {
			f := current.fields[key]
			if f.Format != v.Format || v.Generation < 1 || len(v.Digest) != sha256.Size {
				return turnrecord.ErrConflict
			}
			if !whole && !(current.kind == "surface" && key == "messages") && !(current.prefix.kind != "" && last) {
				continue // Its body was not asked for.
			}
			if v.End != ends[key] {
				return turnrecord.ErrConflict
			}
			if v.End == 0 && (v.Format != turnrecord.UTF8 || !bytes.Equal(v.Digest, sha256.New().Sum(nil))) {
				return turnrecord.ErrConflict
			}
			if f.Format == turnrecord.UTF8 && !utf8.Valid(f.Data) {
				return turnrecord.ErrConflict
			}
		}
		return consume(current)
	}
	_, err := pgx.ForEachRow(rows, []any{&turn, &seq, &header, &messageID, &manifest, &name, &generation, &at, &body, &digest}, func() error {
		id := uuid.UUID(turn.Bytes)
		if name == "" {
			if err := finish(id != current.turn); err != nil {
				return err
			}
			if contiguous && (id == current.turn && int(seq) != current.seq+1 || id != current.turn && seq != 1) {
				return turnrecord.ErrConflict
			}
			current = storedItem{turn: id, seq: int(seq), messageID: messageID, header: header}
			var meta struct{ Type string }
			if json.Unmarshal(manifest, &current.versions) != nil || json.Unmarshal(header, &meta) != nil {
				return turnrecord.ErrConflict
			}
			current.kind = meta.Type
			current.fields = make(map[string]turnrecord.Field, len(current.versions))
			for k, v := range current.versions {
				current.fields[k] = turnrecord.Field{Format: v.Format}
			}
			if meta.Type == "message" || meta.Type == "thought" {
				current.prefix = prefix{kind: meta.Type, messageID: messageID}
			}
			field, ends = "", make(map[string]int64, len(current.versions))
			return nil
		}
		v, ok := current.versions[name]
		if id != current.turn || int(seq) != current.seq || !ok || generation != v.Generation || at != ends[name] ||
			!v.validSegment(int(seq), name, at, body, digest) {
			return fmt.Errorf("%w: item %d field %q at %d", turnrecord.ErrConflict, seq, name, at)
		}
		if name != field {
			h = sha256.New()
			field, head = name, head[:0]
		}
		h.Write(body)
		ends[name] += int64(len(body))
		head = append(head, body[:min(len(body), InlineBytes-len(head))]...)
		if whole || current.kind == "surface" {
			f := current.fields[name]
			if at == 0 && v.End > int64(len(body)) {
				// Never let a damaged length allocate an unbounded buffer.
				f.Data = make([]byte, 0, min(v.End, 8<<20))
			}
			f.Data = append(f.Data, body...)
			current.fields[name] = f
		}
		if ends[name] == v.End {
			if !bytes.Equal(v.Digest, h.Sum(nil)) {
				return turnrecord.ErrConflict
			}
			if current.prefix.kind != "" {
				if !bytes.Equal(head[:previewLength(v.Format, v.End)], v.Head) {
					return turnrecord.ErrConflict
				}
				sum := fieldHash{v.Format, hashState(h), string(v.Head), v.End}
				if name == "content.data" {
					current.prefix.media = sum
				} else {
					current.prefix.body = sum
				}
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return finish(true)
}

var ErrSourceExpired = errors.New("turn field version unavailable")

// ReadSource reads a pinned byte range in one snapshot. The caller must
// authorize access to the owning turn before every read.
func (s *Store) ReadSource(ctx context.Context, source v1.Source, start, end int64) ([]byte, error) {
	return s.readSource(ctx, nil, source, start, end, nil)
}

func (s *Store) readSource(ctx context.Context, session *uuid.UUID, source v1.Source, start, end int64, version *fieldVersion) ([]byte, error) {
	id, err := uuid.Parse(source.TurnID)
	if err != nil || source.Item <= 0 || source.Item > math.MaxInt32 || !source.CanRead(source, start, end) {
		return nil, ErrSourceExpired
	}
	rows, err := s.pool.Query(ctx, `
        select (i.sources -> $3::text) - 'head', s.start_byte, s.body, s.digest
        from turn_items i left join turn_segments s
          on s.turn_id = i.turn_id and s.seq = i.seq and s.field = $3 and s.generation = $4
         and s.start_byte > $5::bigint - $7::bigint and s.start_byte < $6::bigint
         and s.start_byte + octet_length(s.body) > $5
        where i.turn_id = $1 and i.seq = $2 and ($8::uuid is null or exists (
           select from turns where id=i.turn_id and session_id=$8))
        order by s.start_byte`,
		id, source.Item, source.Field, source.Generation, start, end, segmentBytes, session)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []byte
	var v fieldVersion
	for rows.Next() {
		var manifest, body, digest pgtype.DriverBytes
		var offset *int64
		if err := rows.Scan(&manifest, &offset, &body, &digest); err != nil {
			return nil, err
		}
		if v.Generation == 0 {
			if manifest == nil {
				return nil, ErrSourceExpired
			}
			if json.Unmarshal(manifest, &v) != nil {
				return nil, turnrecord.ErrConflict
			}
			available := source
			available.End, available.Generation = v.End, v.Generation
			if !source.CanRead(available, start, end) {
				return nil, ErrSourceExpired
			}
			out = make([]byte, 0, min(end-start, 8<<20))
		}
		if offset == nil {
			continue
		}
		at := *offset
		if !v.validSegment(source.Item, source.Field, at, body, digest) || max(start, at) != start+int64(len(out)) {
			return nil, turnrecord.ErrConflict
		}
		out = append(out, body[max(0, start-at):min(int64(len(body)), end-at)]...)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if v.Generation == 0 {
		return nil, ErrSourceExpired
	}
	if int64(len(out)) != end-start {
		return nil, turnrecord.ErrConflict
	}
	if version != nil {
		*version = v
	}
	if start == 0 && end == v.End {
		sum := sha256.Sum256(out)
		if !bytes.Equal(sum[:], v.Digest) {
			return nil, turnrecord.ErrConflict
		}
	}
	return out, nil
}

// SourceRange is one verified batch. Digest covers the whole value when
// the caller pinned its current end.
type SourceRange struct {
	Data   []byte
	Format string
	Digest []byte
}

func (s *Store) SessionSource(ctx context.Context, session uuid.UUID, source v1.Source, start, end int64) (SourceRange, error) {
	if session == uuid.Nil || start < 0 || start >= end || end > source.End {
		return SourceRange{}, ErrSourceExpired
	}
	if source.Item > 0 {
		var v fieldVersion
		data, err := s.readSource(ctx, &session, source, start, end, &v)
		if err != nil {
			return SourceRange{}, err
		}
		if v.End != source.End {
			if v.Generation != 1 {
				return SourceRange{}, ErrSourceExpired
			}
			v.Digest = nil
		}
		return SourceRange{Data: data, Format: v.Format, Digest: v.Digest}, nil
	}
	// Inputs are immutable. A final failure can replace a stop reason.
	id, err := uuid.Parse(source.TurnID)
	if err != nil || source.Item != 0 {
		return SourceRange{}, ErrSourceExpired
	}
	var data []byte
	// Keep the conversion below OFFSET so the length check and the slice
	// use the same bytes. Inlining this subquery converts the whole JSON twice.
	err = s.pool.QueryRow(ctx, `
 select substring(convert_to(value,'UTF8') from $6::integer for $7::integer)
 from (
   select case $3::text when 'message' then m.message::text when 'failure.message' then t.failure_message
                 when 'failure.data' then t.failure_data::text end as value,
          case when $3='message' or t.ended_at is null then 1 else 2 end as generation
   from turns t left join turn_messages m on t.id=m.turn_id
   where t.id=$1 and t.session_id=$2 offset 0
 ) f where generation=$4 and octet_length(value)=$5`, id, session, source.Field, source.Generation, source.End, start+1, end-start).Scan(&data)
	if errors.Is(err, pgx.ErrNoRows) {
		return SourceRange{}, ErrSourceExpired
	}
	if err != nil {
		return SourceRange{}, err
	}
	if int64(len(data)) != end-start {
		return SourceRange{}, turnrecord.ErrConflict
	}
	format := turnrecord.JSON
	if source.Field == "failure.message" {
		format = turnrecord.UTF8
	}
	return SourceRange{Data: data, Format: format}, nil
}
