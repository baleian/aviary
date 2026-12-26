package store_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/google/uuid"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
	"aviary/supervisor/internal/turnrecord"
)

func (s supervisor) readBody(turn uuid.UUID, id string, start, end int64, want string) {
	s.t.Helper()
	got, err := s.TurnBody(ctx, turn, id, end, start, end)
	if err != nil || string(got) != want {
		s.t.Fatalf("body %s from %d to %d has %d bytes, want %d: %v", id, start, end, len(got), len(want), err)
	}
}

func (s supervisor) bodies() []string {
	s.t.Helper()
	return rows(s.t, s.database, "select distinct body from turn_bodies order by body")
}

func piece(id string, start int, text string) turnrecord.Body {
	return turnrecord.Body{ID: id, Start: int64(start), Data: []byte(text)}
}

// tool returns an update of the tool call, whose output and content are the
// bodies with as much as is given.
func toolWith(output, content string, end int) turnrecord.Change {
	var bodies []string
	for at, id := range map[string]string{"/output": output, "/content": content} {
		if id != "" {
			bodies = append(bodies, fmt.Sprintf(`{"at":%q,"body":%q,"end":%d,"json":true}`, at, id, end))
		}
	}
	change := storetest.Change(1, `{"type":"tool_call","id":"t","output":null,"content":null,"bodies":[`+strings.Join(bodies, ",")+`]}`)
	change.Partial = true
	for name, id := range map[string]string{"output": output, "content": content} {
		if id == "" {
			delete(change.Fields, name)
		}
	}
	return change
}

// The pieces of a body can come long before the item that names it, and from
// another Supervisor. They are cut where the runner likes.
func TestBodies(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	text := `"` + strings.Repeat("x", 64<<10-2) + "🌙가" + strings.Repeat("y", 100<<10) + `"`
	cp := turn.Checkpoint
	save := func(bodies []turnrecord.Body, items ...turnrecord.Change) {
		t.Helper()
		p := progress(cp.RecordedSeq+1, cp.RecordedSeq+1, items)
		p.Bodies = bodies
		var err error
		if cp, err = st.SaveTurnCheckpoint(ctx, st.writer, cp, p); err != nil {
			t.Fatal(err)
		}
		st.checkStorage(2)
	}
	at := 0
	for n, end := range []int{5, 64<<10 - 1, 64<<10 + 3, len(text)} {
		if n == 2 {
			saved, _, err := st.another().RestoreTurn(ctx, turn.ID)
			if err != nil || saved.Checkpoint != cp {
				t.Fatalf("restart: %v", err)
			}
			st.writer = uuid.New()
			if cp, err = st.ClaimTurnWriter(ctx, saved.Checkpoint, st.writer); err != nil {
				t.Fatal(err)
			}
		}
		save([]turnrecord.Body{piece("1", at, text[at:end])})
		at = end
	}
	save(nil, toolWith("1", "", len(text)))
	size := int64(len(text))
	for _, span := range [][2]int64{{0, 1}, {65534, 65535}, {65535, 65537}, {65536, 65537}, {3, 65542}, {size - 1, size}, {0, size}} {
		st.readBody(turn.ID, "1", span[0], span[1], text[span[0]:span[1]])
	}
	for _, read := range []struct {
		turn       uuid.UUID
		id         string
		start, end int64
	}{{turn.ID, "1", 0, size + 1}, {turn.ID, "1", size, size + 1}, {turn.ID, "1", 5, 5}, {turn.ID, "1", -1, 5}, {turn.ID, "2", 0, 1}, {uuid.New(), "1", 0, 1}} {
		if got, err := st.TurnBody(ctx, read.turn, read.id, read.end, read.start, read.end); !errors.Is(err, store.ErrBodyGone) || got != nil {
			t.Errorf("read %+v: %d bytes, %v", read, len(got), err)
		}
	}
	want := `{"id":"t","output":` + text + `,"type":"tool_call"}`
	if items, err := st.TurnItems(ctx, turn.ID); err != nil || len(items) != 1 || string(items[0]) != want {
		t.Fatalf("the item is %.200s: %v", items, err)
	}

	// The value that comes next begins with this one. What was shown before
	// still finds its bytes.
	save([]turnrecord.Body{piece("1", len(text), " \n")}, toolWith("1", "", len(text)+2))
	st.readBody(turn.ID, "1", 0, size, text)
	st.readBody(turn.ID, "1", size-1, size+2, "\" \n")
	// Another one takes its place. Both fields have it.
	save([]turnrecord.Body{piece("7", 0, "[1]")}, toolWith("7", "7", 3))
	if _, err := st.TurnBody(ctx, turn.ID, "1", size, 0, size); !errors.Is(err, store.ErrBodyGone) {
		t.Fatalf("the replaced value: %v", err)
	}
	save([]turnrecord.Body{piece("8", 0, "[2]")}, toolWith("8", "", 3))
	if got := st.bodies(); fmt.Sprint(got) != "[7 8]" {
		t.Fatalf("one field still has body 7: %v", got)
	}
	save(nil, storetest.Change(1, `{"type":"tool_call","id":"t","content":[]}`))
	if items, err := st.TurnItems(ctx, turn.ID); err != nil || len(items) != 1 || string(items[0]) != `{"content":[],"id":"t","type":"tool_call"}` {
		t.Fatalf("the item is %s: %v", items, err)
	}
	if got := st.bodies(); len(got) != 0 {
		t.Fatalf("bodies = %v", got)
	}
}

// What nothing names when the turn ends is gone then, and not before: the
// runner may be about to name it.
func TestUnnamedBodies(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	p := progress(3, 3, nil)
	p.Bodies = []turnrecord.Body{piece("1", 0, "never named"), piece("2", 0, `"named"`), piece("3", 0, `"last"`)}
	cp, err := st.SaveTurnCheckpoint(ctx, st.writer, turn.Checkpoint, p)
	if err != nil {
		t.Fatal(err)
	}
	if cp, err = st.SaveTurnCheckpoint(ctx, st.writer, cp, progress(4, 4, []turnrecord.Change{toolWith("2", "", 7)})); err != nil {
		t.Fatal(err)
	}
	if got := st.bodies(); fmt.Sprint(got) != "[1 2 3]" {
		t.Fatalf("while the turn runs: %v", got)
	}
	final := progress(6, 5, []turnrecord.Change{toolWith("", "3", 6)})
	if _, err := st.FinishTurnRecord(ctx, st.writer, cp, &final, store.Outcome{StopReason: "end_turn"}); err != nil {
		t.Fatal(err)
	}
	if got := st.bodies(); fmt.Sprint(got) != "[2 3]" {
		t.Fatalf("after the turn: %v", got)
	}
	st.checkStorage(2)
	if items, err := st.TurnItems(ctx, turn.ID); err != nil || len(items) != 1 || string(items[0]) != `{"content":"last","id":"t","output":"named","type":"tool_call"}` {
		t.Fatalf("the item is %s: %v", items, err)
	}
}

// Nothing is saved of a step that cannot belong to the turn, and trying again
// would not help. A later step can.
func TestBodiesThatConflict(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	p := progress(1, 1, []turnrecord.Change{textChange("", "", "Hello")})
	p.Bodies = []turnrecord.Body{piece("9", 0, "123")}
	cp, err := st.SaveTurnCheckpoint(ctx, st.writer, turn.Checkpoint, p)
	if err != nil {
		t.Fatal(err)
	}
	tool := func(id string, end int) turnrecord.Change {
		change := toolWith(id, "", end)
		change.Seq = 2
		return change
	}
	for name, step := range map[string]struct {
		pieces []turnrecord.Body
		change turnrecord.Change
	}{
		"an unknown body":           {nil, tool("8", 1)},
		"more than there is":        {nil, tool("9", 4)},
		"a piece too late":          {[]turnrecord.Body{piece("9", 4, "5")}, tool("9", 5)},
		"a piece that comes again":  {[]turnrecord.Body{piece("9", 0, "123")}, tool("9", 3)},
		"a text that ends sooner":   {nil, textChange("Hell", "", "o")},
		"a text that goes on later": {nil, textChange("Hello World", "", "!")},
	} {
		next := progress(2, 2, []turnrecord.Change{step.change})
		next.Bodies = step.pieces
		if _, err := st.SaveTurnCheckpoint(ctx, st.writer, cp, next); !errors.Is(err, turnrecord.ErrConflict) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := st.FinishTurnRecord(ctx, st.writer, cp, &next, store.Outcome{StopReason: "end_turn"}); !errors.Is(err, turnrecord.ErrConflict) {
			t.Errorf("%s at the end: %v", name, err)
		}
	}
	if got, items := st.checkpoint(turn.ID); got != cp || len(items) != 1 || string(items[0].Item) != `{"text":"Hello","type":"message"}` {
		t.Fatalf("a refused step changed the turn: %+v, %+v", got, items)
	}
	next := progress(2, 2, []turnrecord.Change{textChange("Hello", "", " World"), tool("9", 5)})
	next.Bodies = []turnrecord.Body{piece("9", 3, "45")}
	next.Digest[0] = 42
	if cp, err = st.SaveTurnCheckpoint(ctx, st.writer, cp, next); err != nil {
		t.Fatal(err)
	}
	got, items := st.checkpoint(turn.ID)
	if got != cp || got.Digest[0] != 42 || len(items) != 2 || string(items[0].Item) != `{"text":"Hello World","type":"message"}` || string(items[1].Item) != `{"id":"t","output":12345,"type":"tool_call"}` {
		t.Fatalf("the next step: %+v, %+v", got, items)
	}
}

func TestBodyDamage(t *testing.T) {
	for name, damage := range map[string]struct {
		statement string
		gone      bool
	}{
		"missing middle": {"delete from turn_bodies where start_byte=3", false},
		"missing end":    {"delete from turn_bodies where start_byte=6", true},
		"overlap":        {"update turn_bodies set start_byte=2 where start_byte=3", false},
		"same length":    {"update turn_bodies set data='xxx' where start_byte=3", false},
		"swap":           {"update turn_bodies set data=case when start_byte=3 then 'ghi'::bytea else 'def'::bytea end where start_byte>0", false},
		"another body":   {"update turn_bodies set body='2.said'", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			st := open(t)
			turn := st.running(st.session())
			p := progress(1, 1, []turnrecord.Change{storetest.Change(1, `{"type":"thought","text":"abcdefghi"}`)})
			p.Bodies = []turnrecord.Body{piece("1.said", 0, "abc"), piece("1.said", 3, "def"), piece("1.said", 6, "ghi")}
			p.Items[0].Bodies = nil
			if _, err := st.SaveTurnCheckpoint(ctx, st.writer, turn.Checkpoint, p); err != nil {
				t.Fatal(err)
			}
			st.readBody(turn.ID, "1.said", 2, 8, "cdefgh")
			storetest.Exec(t, st.database, damage.statement)
			want := turnrecord.ErrConflict
			if damage.gone {
				want = store.ErrBodyGone
			}
			if out, err := st.TurnBody(ctx, turn.ID, "1.said", 9, 2, 8); !errors.Is(err, want) || out != nil {
				t.Fatalf("read %q: %v, want %v", out, err, want)
			}
			if items, err := st.TurnItems(ctx, turn.ID); !errors.Is(err, want) || items != nil {
				t.Fatalf("items = %s, %v, want %v", items, err, want)
			}
		})
	}
}

// A surface goes on from all that was drawn, which can be long. Only the last
// version is stored.
func TestLongSurface(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	live := turnrecord.New()
	long := strings.Repeat("가", 30_000)
	for n, event := range []string{
		`{"id":"s","message":{"n":1,"text":"` + long + `"}}`,
		`{"id":"t","title":"a tool after it"}`,
		`{"id":"s","message":{"n":2}}`,
		`{"id":"s","message":{"n":3,"text":"` + long + `"}}`,
	} {
		kind := turnrecord.SurfaceUpdate
		if n == 1 {
			kind = "tool.call"
		}
		saved, record, err := st.RestoreTurn(ctx, turn.ID)
		if err != nil {
			t.Fatal(err)
		}
		seq := uint64(n + 1)
		for _, r := range []*turnrecord.Record{live, record} {
			if _, err := r.Add(seq, kind, event); err != nil {
				t.Fatal(err)
			}
		}
		changes, err := record.ChangedItems()
		if err != nil || len(changes) != 1 {
			t.Fatal(changes, err)
		}
		if _, err := st.SaveTurnCheckpoint(ctx, st.writer, saved.Checkpoint, progress(seq, seq, changes)); err != nil {
			t.Fatal(err)
		}
		if got := st.bodies(); n != 1 && fmt.Sprint(got) != fmt.Sprintf("[%d.messages]", seq) {
			t.Fatalf("after event %d: %v", seq, got)
		}
	}
	st.checkStorage(2)
	items, err := st.TurnItems(ctx, turn.ID)
	if want := `{"id":"s","messages":[{"n":1,"text":"` + long + `"},{"n":2},{"n":3,"text":"` + long + `"}],"type":"surface"}`; err != nil || len(items) != 2 || string(items[0]) != want {
		t.Fatalf("the surface is %.200s: %v", items, err)
	}
	card, err := st.CardItems(ctx, turn.SessionID, turn.ID, st.record(turn.ID).Checkpoint.Revision(), 0)
	if err != nil || len(card.Items) != 2 || string(card.Items[0].Item) != `{"id":"s","messages":null,"type":"surface"}` || !card.Partial() {
		t.Fatalf("the page has %+v: %v", card.Items, err)
	}
}

// A page has what the runner left in the item, and where the rest is.
func TestPagesNameBodies(t *testing.T) {
	t.Parallel()
	st := open(t)
	turn := st.running(st.session())
	picture := `{"type":"tool_call","id":"t","title":"draw","content":[{"type":"image","data":"","mimeType":"image/png"}],
		"bodies":[{"at":"/content/0/data","body":"1","end":8,"sha256":"00ff"}]}`
	p := progress(2, 2, []turnrecord.Change{storetest.Change(1, picture)})
	p.Bodies = []turnrecord.Body{piece("1", 0, "iVBORw0K")}
	cp, err := st.SaveTurnCheckpoint(ctx, st.writer, turn.Checkpoint, p)
	if err != nil {
		t.Fatal(err)
	}
	card, err := st.CardItems(ctx, turn.SessionID, turn.ID, cp.Revision(), 0)
	want := v1.Body{At: "/content/0/data", ID: "1", End: 8, SHA256: "00ff"}
	if err != nil || len(card.Items) != 1 || len(card.Items[0].Bodies) != 1 || card.Items[0].Bodies[0] != want ||
		string(card.Items[0].Item) != `{"content":[{"type":"image","data":"","mimeType":"image/png"}],"id":"t","title":"draw","type":"tool_call"}` {
		t.Fatalf("the page has %+v: %v", card.Items, err)
	}
	if card.Partial() {
		t.Fatal("a tool can go on from what a page has")
	}
}
