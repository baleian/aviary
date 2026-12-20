package turnrecord

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestRecordContinuations(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name, kind, data, part string
		size                   int64
	}{
		{"text", messageDelta, `{"message_id":"m","text":"가🌙\u0000\"\n"}`, `"가🌙\u0000\"\n"`, 10},
		{"content", thoughtDelta, `{"message_id":"m","content":{"n":9007199254740993}}`, `[{"n":9007199254740993}]`, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			full, writer := New(), New()
			var parts []Item
			for i := range 64 {
				addEvent(t, full, test.kind, test.data)
				addEvent(t, writer, test.kind, test.data)
				changes, err := writer.ChangedItems()
				if err != nil || len(changes) != 1 {
					t.Fatalf("checkpoint %d: %+v, %v", i, changes, err)
				}
				change := changes[0]
				if change.Seq != 1 || change.StartAt != int64(i)*test.size || i > 0 && string(change.Item) != test.part {
					t.Fatalf("checkpoint %d: offset %d, body %s", i, change.StartAt, change.Item)
				}
				parts = append(parts, change)
				writer.MarkSaved()
				writer.ReleaseSavedText()
				if it := writer.items[0]; it.text.Len() != 0 || len(it.blocks) != 0 {
					t.Fatal("retained committed body")
				}
				if _, err := writer.Items(); err == nil || writer.CheckReplay(full) == nil {
					t.Fatal("treated a released prefix as a complete record")
				}
			}
			item, err := Join(parts)
			if err != nil {
				t.Fatal(err)
			}
			builder := NewRestorer()
			if err := builder.Append(parts); err != nil {
				t.Fatal(err)
			}
			restored, err := builder.Finish(nil)
			if err != nil || restored.CheckReplay(full) != nil {
				t.Fatalf("direct restore differs from replay: %v", err)
			}
			addEvent(t, restored, test.kind, test.data)
			more, err := restored.ChangedItems()
			if err != nil || len(more) != 1 || more[0].StartAt != 64*test.size || string(more[0].Item) != test.part {
				t.Fatalf("continuation after restore: %v, %v", more, err)
			}
			want, err := full.ChangedItems()
			if err != nil || !reflect.DeepEqual([]Item{item}, want) {
				t.Fatalf("joined = %+v, want %+v, %v", item, want, err)
			}
		})
	}
}

func TestRecordLongMessageWrites(t *testing.T) {
	t.Parallel()
	r := New()
	piece := strings.Repeat("a", 64<<10)
	for i := range 32 {
		addEvent(t, r, messageDelta, `{"text":"`+piece+`"}`)
		changes, err := r.ChangedItems()
		if err != nil || len(changes) != 1 || changes[0].StartAt != int64(i*len(piece)) || len(changes[0].Item) > len(piece)+64 {
			t.Fatalf("checkpoint %d did not write just the new text: %v", i, err)
		}
		r.MarkSaved()
	}
}

func TestJoinRejectsInvalidContinuations(t *testing.T) {
	t.Parallel()
	first := Item{Seq: 2, Item: json.RawMessage(`{"type":"message","text":"가"}`)}
	second := Item{Seq: 2, StartAt: 3, Item: json.RawMessage(`"b"`)}
	for _, parts := range [][]Item{
		{second}, {first, first}, {first, second, second},
		{first, {Seq: 2, StartAt: 4, Item: second.Item}},
		{first, {Seq: 3, StartAt: 3, Item: second.Item}},
		{first, {Seq: 2, StartAt: 3, Item: json.RawMessage(`""`)}},
		{first, {Seq: 2, StartAt: 3, Item: json.RawMessage(`[{}]`)}},
		{{Seq: 2, Item: json.RawMessage(`{"type":"thought","content":[1,2,3]}`)}, second},
		{{Seq: 2, Item: json.RawMessage(`{"type":"plan"}`)}, second},
	} {
		builder := NewRestorer()
		if err := builder.Append([]Item{{Seq: 1, Item: json.RawMessage(`{"type":"message","text":"a"}`)}}); err != nil {
			t.Fatal(err)
		}
		if err := builder.Append(parts); err == nil {
			t.Fatalf("restored invalid parts: %+v", parts)
		}
		if _, err := Join(parts); !errors.Is(err, ErrConflict) {
			t.Fatalf("join %+v: %v", parts, err)
		}
	}
}

func TestRecordInlineBoundary(t *testing.T) {
	t.Parallel()
	prefix := strings.Repeat("a", inlineTextBytes-len("가"))
	first := Item{Seq: 1, Item: json.RawMessage(`{"type":"thought","text":"` + prefix + `"}`)}
	tail, err := TailOf(first)
	if err != nil {
		t.Fatal(err)
	}
	row, next, err := tail.Append(Item{Seq: 1, StartAt: int64(len(prefix)), Item: json.RawMessage(`"가"`)})
	if err != nil || row.StartAt != 0 || string(row.Item) != `{"type":"thought","text":"`+prefix+`가"}` {
		t.Fatalf("at limit: %+v, %v", row, err)
	}
	for _, change := range []Item{
		{Seq: 1, StartAt: inlineTextBytes, Item: json.RawMessage(`"!"`)},
		{Seq: 1, StartAt: inlineTextBytes + 1, Item: json.RawMessage(`"\u0000🌙"`)},
	} {
		tail, err = TailOf(row)
		if err != nil || tail != next {
			t.Fatalf("restored tail: %+v, %v, want %+v", tail, err, next)
		}
		row, next, err = tail.Append(change)
		if err != nil || !reflect.DeepEqual(row, change) {
			t.Fatalf("after limit: %+v, %v, want %+v", row, err, change)
		}
	}
}

func TestRestoreTailMatchesPhysicalRow(t *testing.T) {
	t.Parallel()
	builder := NewRestorer()
	if builder.Tail() != (Tail{}) {
		t.Fatal("empty record has a tail")
	}
	for _, parts := range [][]Item{
		{{Seq: 1, MessageID: `"m"`, Item: json.RawMessage(`{"type":"message","text":"가"}`)},
			{Seq: 1, StartAt: 3, Item: json.RawMessage(`"b"`)}},
		{{Seq: 2, MessageID: `"m2"`, Item: json.RawMessage(`{"type":"thought","text":"가🌙"}`)}},
		{{Seq: 3, Item: json.RawMessage(`{"type":"message","content":[1]}`)},
			{Seq: 3, StartAt: 1, Item: json.RawMessage(`[2,3]`)}},
		{{Seq: 4, Item: json.RawMessage(`{"type":"message","text":"` + strings.Repeat("x", inlineTextBytes+1) + `"}`)}},
		{{Seq: 5, Item: json.RawMessage(`{"type":"tool_call","id":"call"}`)}},
	} {
		if err := builder.Append(parts); err != nil {
			t.Fatal(err)
		}
		want, err := TailOf(parts[len(parts)-1])
		if err != nil || builder.Tail() != want {
			t.Fatalf("item %d: tail = %+v, want %+v, %v", parts[0].Seq, builder.Tail(), want, err)
		}
	}
}
