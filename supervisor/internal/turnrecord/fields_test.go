package turnrecord

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestRecordContinuations(t *testing.T) {
	for _, test := range []struct{ kind, data, name, piece string }{
		{messageDelta, `{"message_id":"m","text":"가🌙\u0000\"\n"}`, "text", "가🌙\x00\"\n"},
		{thoughtDelta, `{"message_id":"m","content":{"n":9007199254740993}}`, "content", `{"n":9007199254740993}` + "\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			full, writer := New(), New()
			var field Field
			for i := range 64 {
				addEvent(t, full, test.kind, test.data)
				addEvent(t, writer, test.kind, test.data)
				changes, err := writer.ChangedItems()
				if err != nil || len(changes) != 1 {
					t.Fatal(err)
				}
				change := changes[0]
				piece := change.Fields[test.name]
				if change.Seq != 1 || change.Offset != int64(i*len(test.piece)) || string(piece.Data) != test.piece {
					t.Fatalf("checkpoint %d: %+v", i, change)
				}
				field.Format = piece.Format
				field.Data = append(field.Data, piece.Data...)
				writer.MarkSaved()
				writer.ReleaseSavedText()
				if _, err := writer.Items(); err == nil {
					t.Fatal("released text exposed")
				}
				item, err := Assemble(1, change.MessageID, change.Header, map[string]Field{test.name: field})
				if err != nil {
					t.Fatal(err)
				}
				restored, err := Restore([]Item{item}, nil)
				if err != nil || restored.CheckReplay(full) != nil {
					t.Fatalf("restore %d: %v", i, err)
				}
				if i%2 == 1 {
					writer = restored
				}
			}
		})
	}
}

func TestRecordLongMessageWrites(t *testing.T) {
	r := New()
	piece := strings.Repeat("a", 64<<10)
	for i := range 32 {
		addEvent(t, r, messageDelta, `{"text":"`+piece+`"}`)
		changes, err := r.ChangedItems()
		if err != nil || len(changes) != 1 || changes[0].Offset != int64(i*len(piece)) || !bytes.Equal(changes[0].Fields["text"].Data, []byte(piece)) {
			t.Fatalf("checkpoint %d did not write just the new bytes: %v", i, err)
		}
		r.MarkSaved()
	}
}

func TestToolFields(t *testing.T) {
	r := New()
	addEvent(t, r, toolCall, `{"id":"a","input":{"n":9007199254740993},"output":"old"}`)
	r.MarkSaved()
	addEvent(t, r, toolUpdate, `{"id":"a","output":"new"}`)
	addEvent(t, r, toolUpdate, `{"id":"a","input":{"n": 9007199254740993},"status":"completed"}`)
	for range 2 {
		changes, err := r.ChangedItems()
		if err != nil || len(changes) != 1 || !reflect.DeepEqual(changes[0].Fields, map[string]Field{"output": {UTF8, []byte("new")}}) {
			t.Fatalf("%+v %v", changes, err)
		}
	}
	r.MarkSaved()
	addEvent(t, r, toolUpdate, `{"id":"a","output":"new"}`)
	if changes, err := r.ChangedItems(); err != nil || len(changes) != 0 {
		t.Fatal(changes, err)
	}
}

func TestSurfaceFieldsAtFirstWait(t *testing.T) {
	for _, test := range []struct {
		name  string
		saved int
		want  string
	}{
		{"new", 0, `[{"n":1},{"n":2}]`},
		{"updated", 1, `[{"n":1},{"n":2}]`},
		{"unchanged", 2, ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := New()
			for i, data := range []string{`{"id":"s","message":{"n":1}}`, `{"id":"s","message":{"n":2}}`} {
				addEvent(t, r, SurfaceUpdate, data)
				if i < test.saved {
					r.MarkSaved()
				}
			}
			addEvent(t, r, SurfaceWaiting, `{"id":"s","request":"1"}`)
			changes, err := r.ChangedItems()
			if err != nil || len(changes) != 1 || changes[0].Partial != (test.saved > 0) ||
				string(changes[0].Fields["messages"].Data) != test.want {
				t.Fatalf("surface at first wait = %+v, %v", changes, err)
			}
		})
	}
}

func TestBlockFraming(t *testing.T) {
	for _, blocks := range [][]json.RawMessage{
		{json.RawMessage(`{"type":"image","data":"AB=="}`), json.RawMessage(`{"type":"audio","data":"AA\nE="}`)},
		{json.RawMessage(`{"data":"AAE=","type":"audio","meta":{"data":3}}`), json.RawMessage(`{"type":"image","data":"Ag=="}`)},
		{json.RawMessage(`{"type":"other","data":42}`), json.RawMessage(`{"type":"resource_link","uri":"a\nb"}`)},
	} {
		c := Change{Fields: make(map[string]Field)}
		c.blocks(blocks)
		decoded, err := decodeBlocks(c.Fields["content"].Data, c.Fields["content.data"].Data, true)
		if err != nil || !reflect.DeepEqual(decoded, blocks) {
			t.Fatalf("%s, %v", decoded, err)
		}
	}
	for _, data := range [][]byte{nil, {1}, {1, 2, 3}} {
		if validateBlocks([]byte("{\"type\":\"image\",\"data\":2}\n"), data) == nil {
			t.Fatal("wrong binary length accepted")
		}
	}
}

func TestReplayComparesPieces(t *testing.T) {
	r := New()
	addEvent(t, r, messageDelta, `{"text":"가\u0000xyz"}`)
	addEvent(t, r, thoughtDelta, `{"content":{"type":"audio","data":"AAE="}}`)
	replay := r.Replay()
	addEvent(t, replay, messageDelta, `{"text":"가\u0000"}`)
	if r.CheckReplay(replay) == nil {
		t.Fatal("accepted a prefix")
	}
	addEvent(t, replay, messageDelta, `{"text":"xyz"}`)
	addEvent(t, replay, thoughtDelta, `{"content":{"data":"AAE=","type":"audio"}}`)
	if err := r.CheckReplay(replay); err != nil || len(replay.items[0].text) != 0 {
		t.Fatal("duplicate text or inconsistent replay", err)
	}
	for _, bad := range []string{`{"text":"가\u0000xyZ"}`, `{"text":"가\u0000xyz!"}`, `{"content":{"id":1}}`} {
		if _, err := r.Replay().Add(messageDelta, bad); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}

func TestFramedMediaOffset(t *testing.T) {
	for _, prepare := range []bool{false, true} {
		r := New()
		const delta = `{"content":{"type":"image","data":"YWJjZA=="}}`
		const line = `{"type":"image","data":4}` + "\n"
		for i := range 3 {
			addEvent(t, r, messageDelta, delta)
			if prepare || i > 0 {
				for range 2 {
					changes, err := r.ChangedItems()
					if err != nil || len(changes) != 1 || changes[0].Offset != int64(i*len(line)) ||
						string(changes[0].Fields["content"].Data) != line || string(changes[0].Fields["content.data"].Data) != "abcd" {
						t.Fatalf("block %d, prepared %t: %+v, %v", i, prepare, changes, err)
					}
				}
			}
			r.MarkSaved()
			if i == 1 {
				r.ReleaseSavedText()
			}
		}
	}
}
