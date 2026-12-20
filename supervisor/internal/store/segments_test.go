package store_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
	"aviary/supervisor/internal/turnrecord"
)

// Check the persisted manifest against the original bytes, independently
// of the record assembler and history JSON.
func (s supervisor) source(id uuid.UUID, seq int, field, format string, body []byte) v1.Source {
	s.t.Helper()
	result := rows(s.t, s.database, fmt.Sprintf("select (sources -> '%s')::text from turn_items where turn_id='%s' and seq=%d", field, id, seq))
	var v struct {
		Format          string
		Generation, End int64
		Digest          []byte
	}
	hash := sha256.Sum256(body)
	if len(result) != 1 || json.Unmarshal([]byte(result[0]), &v) != nil || v.Format != format || v.End != int64(len(body)) || !bytes.Equal(v.Digest, hash[:]) {
		s.t.Fatalf("field %s: %v", field, result)
	}
	ref := v1.Source{TurnID: id.String(), Item: seq, Field: field, Generation: v.Generation, End: v.End}
	s.readBytes(ref, 0, v.End, body)
	return ref
}

func (s supervisor) readBytes(ref v1.Source, start, end int64, want []byte) {
	s.t.Helper()
	got, err := s.ReadSource(ctx, ref, start, end)
	if err != nil || !bytes.Equal(got, want) {
		s.t.Fatalf("read %+v [%d,%d): got %d bytes, want %d: %v", ref, start, end, len(got), len(want), err)
	}
}

func TestSourceBoundaries(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	text := strings.Repeat("x", (64<<10)-1) + "🌙가\x00\n\"\\<>&\u2028"
	for _, pieces := range [][]string{{text}, {text[:128], text[128 : len(text)-3], text[len(text)-3:]}} {
		turn := st.running(session)
		id, cp := turn.ID, turn.Checkpoint
		var first v1.Source
		var offset int64
		for n, part := range pieces {
			next, err := st.SaveTurnCheckpoint(ctx, st.writer, cp, progress(uint64(n+1), uint64(n+1), []turnrecord.Change{textChange(offset, `"m"`, part)}))
			if err != nil {
				t.Fatal(err)
			}
			offset += int64(len(part))
			ref := st.source(id, 1, "text", "utf8", []byte(text[:offset]))
			if n == 0 {
				first = ref
			}
			st.readBytes(first, 0, first.End, []byte(text[:first.End]))
			st.readBytes(ref, first.End, ref.End, []byte(text[first.End:offset]))
			if ref.Generation != 1 {
				t.Fatal(ref)
			}
			if n == 0 {
				other := st.another()
				saved, _, err := other.RestoreTurn(ctx, id)
				if err != nil || saved.Checkpoint != next {
					t.Fatalf("restart: %v", err)
				}
				st.writer = uuid.New()
				cp, err = other.ClaimTurnWriter(ctx, saved.Checkpoint, st.writer)
				if err != nil {
					t.Fatal(err)
				}
			} else {
				cp = next
			}
		}
		full := st.source(id, 1, "text", "utf8", []byte(text))
		for _, span := range [][2]int64{{0, 0}, {65535, 65537}, {65536, 65537}, {65534, 65542}, {full.End, full.End}} {
			st.readBytes(full, span[0], span[1], []byte(text[span[0]:span[1]]))
		}
		if _, err := st.ReadSource(ctx, first, 0, first.End+1); !errors.Is(err, store.ErrSourceExpired) {
			t.Fatal(err)
		}
		st.finishRecord(id, st.writer, store.Outcome{StopReason: "end_turn"})
		items, err := st.TurnItems(ctx, id)
		var value struct{ Text string }
		if err != nil || len(items) != 1 || json.Unmarshal(items[0], &value) != nil || value.Text != text {
			t.Fatalf("round trip: %v", err)
		}
	}
}

func TestSourceRepartition(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	body := []byte("가🌙\\\x00")
	cp, err := st.SaveTurnCheckpoint(ctx, st.writer, turn.Checkpoint, progress(1, 1, []turnrecord.Change{textChange(0, "", string(body))}))
	if err != nil {
		t.Fatal(err)
	}
	ref := st.source(turn.ID, 1, "text", "utf8", body)
	// Replace one physical row with single bytes without touching the
	// manifest. Compute each position's verification value in PostgreSQL.
	storetest.Exec(t, st.database, `delete from turn_segments where turn_id=$1`, turn.ID)
	storetest.Exec(t, st.database, `insert into turn_segments
        (turn_id,seq,field,generation,start_byte,body,digest)
        select $1,1,'text',1,n,b,sha256(int8send(1)||int8send(1)||int8send(n::bigint)||
            convert_to('text','UTF8')||decode('00','hex')||convert_to('utf8','UTF8')||decode('00','hex')||b)
        from generate_series(0,octet_length($2::bytea)-1) n
        cross join lateral (select substring($2::bytea from n+1 for 1)) f(b)`, turn.ID, body)
	st.readBytes(ref, 0, ref.End, body)
	st.readBytes(ref, 2, 6, body[2:6])
	restored, _, err := st.RestoreTurn(ctx, turn.ID)
	if err != nil || restored.Checkpoint != cp {
		t.Fatal("changed logical checkpoint", err)
	}
	if _, err := st.SaveTurnCheckpoint(ctx, st.writer, restored.Checkpoint, progress(2, 2, []turnrecord.Change{textChange(ref.End, "", "!")})); err != nil {
		t.Fatal(err)
	}
	st.readBytes(ref, 0, ref.End, body)
	st.source(turn.ID, 1, "text", "utf8", append(body, '!'))
}

func TestSourceReplacement(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	id, cp := turn.ID, turn.Checkpoint
	record := turnrecord.New()
	save := func(kind, data string) {
		t.Helper()
		if _, err := record.Add(kind, data); err != nil {
			t.Fatal(err)
		}
		changes, err := record.ChangedItems()
		if err != nil {
			t.Fatal(err)
		}
		n := cp.RecordedSeq + 1
		cp, err = st.SaveTurnCheckpoint(ctx, st.writer, cp, progress(n, n, changes))
		if err != nil {
			t.Fatal(err)
		}
		record.MarkSaved()
	}
	arg := `{"n":9007199254740993,"body":"` + strings.Repeat("x", 130000) + `"}`
	save("tool.call", `{"id":"a","input":`+arg+`,"output":"old","content":[{"type":"image","data":"AP8="}]}`)
	input := st.source(id, 1, "input", "json", []byte(arg))
	old := st.source(id, 1, "output", "utf8", []byte("old"))
	image := st.source(id, 1, "content.data", "binary", []byte{0, 255})
	storetest.Exec(t, st.database, `alter table turn_segments add constraint no_rewrite check(field<>'input') not valid`)
	save("tool.update", `{"id":"a","output":"new"}`)
	current := st.source(id, 1, "output", "utf8", []byte("new"))
	if old.Generation >= current.Generation || st.source(id, 1, "input", "json", []byte(arg)) != input {
		t.Fatal("wrong field generation")
	}
	if _, err := st.ReadSource(ctx, old, 0, old.End); !errors.Is(err, store.ErrSourceExpired) {
		t.Fatal("stale output", err)
	}
	st.readBytes(image, 1, 2, []byte{255})
	save("tool.update", `{"id":"a","status":"completed","content":[]}`)
	if _, err := st.ReadSource(ctx, image, 0, 2); !errors.Is(err, store.ErrSourceExpired) {
		t.Fatal("stale media", err)
	}
	st.readBytes(current, 0, 3, []byte("new"))
	if got := rows(t, st.database, "select field from turn_segments order by field"); fmt.Sprint(got) != "[content input input output]" {
		t.Fatal(got)
	}
	st.checkStorage(2)
}

func TestSourceBlocks(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	id, cp := turn.ID, turn.Checkpoint
	raw := bytes.Repeat([]byte{0xff, 0, 1, 2}, 20000)
	image := `{"type":"image","data":"` + base64.StdEncoding.EncodeToString(raw) + `","mimeType":"image/png"}`
	link := `{"type":"resource_link","uri":"` + strings.Repeat("가", 24000) + `"}`
	record := turnrecord.New()
	var first v1.Source
	replay := turnrecord.New()
	for n, block := range []string{image, link, image} {
		if _, err := replay.Add("thought.delta", `{"content":`+block+`}`); err != nil {
			t.Fatal(err)
		}
		if _, err := record.Add("thought.delta", `{"content":`+block+`}`); err != nil {
			t.Fatal(err)
		}
		edits, err := record.ChangedItems()
		if err != nil {
			t.Fatal(err)
		}
		cp, err = st.SaveTurnCheckpoint(ctx, st.writer, cp, progress(uint64(n+1), uint64(n+1), edits))
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			first = st.source(id, 1, "content.data", "binary", raw)
		}
		st.readBytes(first, 65535, 65537, raw[65535:65537])
		saved, restored, err := st.another().RestoreTurn(ctx, id)
		if err != nil || saved.Checkpoint != cp || restored.CheckReplay(replay) != nil {
			t.Fatalf("block %d: %v", n, err)
		}
		restored.ReleaseSavedText()
		record = restored
	}
	line := `{"type":"image","data":80000,"mimeType":"image/png"}` + "\n"
	lines := []byte(line + link + "\n" + line)
	ref := st.source(id, 1, "content", "blocks", lines)
	st.readBytes(ref, 65534, 65538, lines[65534:65538])
	st.source(id, 1, "content.data", "binary", bytes.Repeat(raw, 2))
	got, err := st.TurnItems(ctx, id)
	if err != nil || !reflect.DeepEqual(got, []json.RawMessage{json.RawMessage(`{"type":"thought","content":[` + image + "," + link + "," + image + "]}")}) {
		t.Fatal("block order or bytes changed", err)
	}
}

func TestSourceDamage(t *testing.T) {
	for name, damage := range map[string]string{
		"missing middle": "delete from turn_segments where start_byte=3",
		"missing end":    "delete from turn_segments where start_byte=6",
		"overlap":        "update turn_segments set start_byte=2 where start_byte=3",
		"same length":    "update turn_segments set body='xxx' where start_byte=3",
		"swap":           "update turn_segments set body=case when start_byte=3 then 'ghi'::bytea else 'def'::bytea end where start_byte>0",
		"format":         `update turn_items set sources=jsonb_set(sources,'{text,format}','"json"')`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st := open(t)
			turn := st.running(st.session())
			cp := turn.Checkpoint
			for i, part := range []string{"abc", "def", "ghi"} {
				n := uint64(i + 1)
				var err error
				cp, err = st.SaveTurnCheckpoint(ctx, st.writer, cp, progress(n, n, []turnrecord.Change{textChange(int64(i*3), "", part)}))
				if err != nil {
					t.Fatal(err)
				}
			}
			ref := st.source(turn.ID, 1, "text", "utf8", []byte("abcdefghi"))
			storetest.Exec(t, st.database, damage)
			if out, err := st.ReadSource(ctx, ref, 2, 8); !errors.Is(err, turnrecord.ErrConflict) || out != nil {
				t.Fatalf("partial read: %s %v", out, err)
			}
			if items, err := st.TurnItems(ctx, turn.ID); !errors.Is(err, turnrecord.ErrConflict) || items != nil {
				t.Fatalf("history: %s %v", items, err)
			}
			if _, record, err := st.RestoreTurn(ctx, turn.ID); !errors.Is(err, turnrecord.ErrConflict) || record != nil {
				t.Fatalf("restore: %v", err)
			}
		})
	}
}
