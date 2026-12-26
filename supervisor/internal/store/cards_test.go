package store_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
	"aviary/supervisor/internal/turnrecord"
)

// Pages are read without a single body.
func TestCardsWithoutBodies(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	id := st.running(session).ID
	var events []string
	for i := 1; i <= 35; i++ {
		events = append(events, "tool.call", fmt.Sprintf(`{"id":"%d","title":"call %d"}`, i, i))
	}
	arg := `{"n":9007199254740993,"details":"` + strings.Repeat("x", 6000) + `"}`
	p := progress(1, 1, nil)
	p.Bodies = []turnrecord.Body{piece("1", 0, arg)}
	if _, err := st.SaveTurnCheckpoint(ctx, st.writer, st.record(id).Checkpoint, p); err != nil {
		t.Fatal(err)
	}
	events = append(events, turnrecord.ApprovalRequested, fmt.Sprintf(`{"id":"37","options":[{"id":"once"}],"tool_call":null,
		"bodies":[{"at":"/tool_call","body":"1","end":%d,"json":true}]}`, len(arg)))
	cp := st.request(id, st.writer, events...)
	asked := v1.Body{At: "/tool_call", ID: "1", End: int64(len(arg)), JSON: true}
	conn, err := pgx.Connect(ctx, st.database)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, "lock table turn_bodies in access exclusive mode"); err != nil {
		t.Fatal(err)
	}
	read, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	for _, items := range []bool{false, true} {
		tasks, err := st.History(read, session, store.HistoryQuery{Limit: 1, Before: 100, Items: items, Messages: true, Details: true})
		if err != nil {
			t.Fatal(err)
		}
		card := tasks.Cards[id]
		if card == nil || len(card.Waiting) != 1 || card.Waiting[0].ItemSeq != 36 || !bytes.Contains(card.Waiting[0].Question, []byte("once")) || !bytes.Contains(card.Waiting[0].Question, []byte(`"body":"1"`)) || len(card.Items) > 32 {
			t.Fatal("off-page approval", card)
		}
	}
	cards, err := st.Cards(read, session, 100, 1, nil)
	if err != nil || len(cards) != 1 {
		t.Fatal(err, len(cards))
	}
	c := cards[0]
	if len(c.Items) != 32 || c.NextItem != 32 || c.Revision != cp.Revision() || len(c.Waiting) != 1 || c.Waiting[0].ItemSeq != 36 {
		t.Fatal("first page or pending question", c.NextItem, c.Waiting)
	}
	page, err := st.CardItems(read, session, id, c.Revision, c.NextItem)
	if err != nil || len(page.Items) != 4 || page.NextItem != 0 || page.Items[0].Seq != 33 || !bytes.Contains(page.Items[0].Item, []byte("call 33")) || len(page.Items[3].Bodies) != 1 || page.Items[3].Bodies[0] != asked || bytes.Contains(page.Items[3].Item, []byte("details")) {
		t.Fatal("missing page or leaked body", err, page.Items)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	st.readBody(id, "1", 0, asked.End, arg)
	if _, _, err := st.AnswerTurnRequest(ctx, id, "37", choice("answer")); err != nil {
		t.Fatal(err)
	}
	if _, err := st.CardItems(ctx, session, id, c.Revision, c.NextItem); !errors.Is(err, store.ErrChanged) {
		t.Fatal("stale page", err)
	}
}

func TestCardTextCrossesInlineLimit(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	turn := st.running(session)
	original := strings.Repeat("x", 1023) + "🌙" + strings.Repeat("z", 4096-1027)
	cp := turn.Checkpoint
	said := ""
	for i, added := range []string{original, "끝", "!"} {
		var err error
		cp, err = st.SaveTurnCheckpoint(ctx, st.writer, cp, progress(uint64(i+1), uint64(i+1), []turnrecord.Change{textChange(said, `"m"`, added)}))
		said += added
		if err != nil {
			t.Fatal(err)
		}
		cards, err := st.Cards(ctx, session, 10, 1, nil)
		if err != nil || len(cards) != 1 || len(cards[0].Items) != 1 {
			t.Fatal(err)
		}
		c := cards[0]
		excerpts, source := c.Items[0].Excerpts(turn.ID.String())
		if source == nil || source.End != int64(len(said)) {
			t.Fatal("source", source)
		}
		var shown struct{ Text string }
		if err := json.Unmarshal(c.Items[0].Item, &shown); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if shown.Text != original || len(excerpts) != 0 || c.Partial() {
				t.Fatal("lost inline text")
			}
		} else if shown.Text != original[:1023] || !utf8.ValidString(shown.Text) || len(excerpts) != 1 || excerpts[0] != *source || !c.Partial() {
			t.Fatal("invalid prefix", excerpts)
		}
		saved, _, err := st.RestoreTurn(ctx, turn.ID)
		if err != nil || saved.Checkpoint != cp {
			t.Fatal("restore", err)
		}
		cp = saved.Checkpoint
	}
}

func TestCardInputAndFailure(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	turn := st.running(session)
	text := strings.Repeat("🐈", 4097)
	message := `{"parts":[{"text":"` + text + `"}],"role":"ROLE_USER"}`
	storetest.Exec(t, st.database, `insert into turn_messages(turn_id,message) values ($1,$2::jsonb)`, turn.ID, message)
	data := `{"value":"` + text + `","n":9007199254740993}`
	st.finishRecord(turn.ID, st.writer, store.Outcome{Failure: store.Failure{Reason: store.FailureRunner, Message: text, Data: json.RawMessage(data)}})
	cards, err := st.Cards(ctx, session, 10, 1, nil)
	if err != nil || len(cards) != 1 {
		t.Fatal(err)
	}
	c := cards[0]
	if len(c.Excerpts) != 3 || c.Excerpts[0].Media || len(c.Message) > 3000 || !bytes.Contains(c.Message, []byte(text[:512*4])) || c.Failure == nil || c.Failure.Message != text[:512*4] || len(c.Failure.Data) > 0 {
		t.Fatal("incomplete previews", c.Excerpts)
	}
	for _, ref := range c.Excerpts {
		whole, err := st.TurnBody(ctx, turn.ID, ref.ID, ref.End, 0, ref.End)
		if err != nil || !bytes.Contains(whole, []byte(text)) {
			t.Fatal(ref, err)
		}
		if ref.ID == store.FailureDataBody && !bytes.Contains(whole, []byte("9007199254740993")) {
			t.Fatal("rounded ID")
		}
		st.readBody(turn.ID, ref.ID, 0, ref.End, string(whole))
		if slice, err := st.TurnBody(ctx, turn.ID, ref.ID, ref.End, 1, 21); err != nil || !bytes.Equal(slice, whole[1:21]) {
			t.Fatal(ref, err)
		}
		for _, size := range []int64{ref.End - 1, ref.End + 1} {
			if _, err := st.TurnBody(ctx, turn.ID, ref.ID, size, 0, 1); !errors.Is(err, store.ErrBodyGone) {
				t.Fatal(err)
			}
		}
	}
}

func TestCardLargeIdentifiers(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	turn := st.running(session)
	toolID := strings.Repeat("a", 65507)
	messageID := `"` + strings.Repeat("m", 60<<10) + `"`
	items := changesOf(`{"type":"tool_call","id":"`+toolID+`"}`, `{"type":"message","text":"ok","message_id":`+messageID+`}`)
	cp, err := st.SaveTurnCheckpoint(ctx, st.writer, turn.Checkpoint, progress(2, 2, items))
	if err != nil {
		t.Fatal(err)
	}
	page, err := st.CardItems(ctx, session, turn.ID, cp.Revision(), 0)
	if err != nil || len(page.Items) != 2 || page.NextItem != 0 || !bytes.Contains(page.Items[0].Item, []byte(toolID)) || page.Items[1].MessageID != messageID {
		t.Fatal("large identifiers on the same page", err)
	}
}

func TestCardPages(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	turn := st.running(session)
	const count = 33
	var items []string
	for i := range count {
		items = append(items, fmt.Sprintf(`{"type":"tool_call","id":"%d","title":"%s"}`, i, strings.Repeat("x", 4000)))
	}
	cp, err := st.SaveTurnCheckpoint(ctx, st.writer, turn.Checkpoint, progress(count, count, changesOf(items...)))
	if err != nil {
		t.Fatal(err)
	}
	for _, page := range []struct{ after, items, next int }{{0, count - 1, count - 1}, {1, count - 1, 0}, {count - 1, 1, 0}, {count, 0, 0}} {
		got, err := st.CardItems(ctx, session, turn.ID, cp.Revision(), page.after)
		if err != nil || len(got.Items) != page.items || got.NextItem != page.next {
			t.Fatalf("after %d: %d items, then %d: %v", page.after, len(got.Items), got.NextItem, err)
		}
		for i, item := range got.Items {
			if n := page.after + i; item.Seq != n+1 || !bytes.Contains(item.Item, fmt.Appendf(nil, `"id":"%d"`, n)) {
				t.Fatalf("item %d is %.100s", n, item.Item)
			}
		}
	}
}

func TestHistoryLargeReceipt(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	id := st.running(session).ID
	for _, request := range []string{"1", "2"} {
		st.request(id, st.writer, turnrecord.ApprovalRequested, `{"id":"`+request+`","options":[{"id":"once"}]}`)
	}
	query := store.HistoryQuery{Before: 100, Limit: 1, Items: true}
	if page, err := st.History(ctx, session, query); err != nil || page.Active[id] == nil || len(page.Active[id].Requests) != 2 {
		t.Fatal("missing live requests", err)
	}
	answer := choice("m")
	answer.Message = json.RawMessage(`{"messageId":"m","parts":[{"text":"once"}],"metadata":{"note":"` + strings.Repeat("x", 128<<10) + `"}}`)
	if _, _, err := st.AnswerTurnRequest(ctx, id, "1", answer); err != nil {
		t.Fatal(err)
	}
	page, err := st.History(ctx, session, query)
	if err != nil || page.Active[id] != nil || page.Cards[id] == nil || len(page.Cards[id].Waiting) != 1 || page.Cards[id].Waiting[0].ID != "2" {
		t.Fatal("large receipt must leave the next question on the snapshot", err)
	}
}

// A preview of a message shows its text, and says that there are files too.
func TestFilesBehindPreviews(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	turn := st.running(session)
	long := strings.Repeat("x", 9000)
	for files, parts := range map[bool]string{true: `,{"url":"/v1/files/a","mediaType":"image/png"}`, false: ""} {
		storetest.Exec(t, st.database, `delete from turn_messages`)
		storetest.Exec(t, st.database, `insert into turn_messages(turn_id,message) values ($1,$2::json)`, turn.ID, `{"parts":[{"text":"`+long+`"}`+parts+`]}`)
		cards, err := st.Cards(ctx, session, 10, 1, nil)
		if err != nil || len(cards) != 1 {
			t.Fatal(err)
		}
		if refs := cards[0].Excerpts; len(refs) != 1 || refs[0].ID != store.MessageBody || refs[0].Item != 0 || !refs[0].JSON || refs[0].Media != files || bytes.Contains(cards[0].Message, []byte(long)) {
			t.Fatalf("excerpts of a message with files %t: %+v", files, refs)
		}
	}
}
