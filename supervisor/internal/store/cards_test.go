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

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/store/storetest"
	"aviary/supervisor/internal/turnrecord"
)

func TestCardsWithoutSegments(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	id := st.running(session).ID
	var events []string
	for i := 1; i <= 35; i++ {
		events = append(events, "tool.call", fmt.Sprintf(`{"id":"%d","title":"call %d"}`, i, i))
	}
	arg := `{"n":9007199254740993,"details":"` + strings.Repeat("x", 6000) + `"}`
	events = append(events, turnrecord.ApprovalRequested, `{"id":"9","options":[{"id":"once"}],"tool_call":`+arg+`}`)
	cp := st.request(id, st.writer, events...)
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
	if _, err := tx.Exec(ctx, "lock table turn_segments in access exclusive mode"); err != nil {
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
		if card == nil || len(card.Waiting) != 1 || card.Waiting[0].ItemSeq != 36 || !bytes.Contains(card.Waiting[0].Question, []byte("once")) || len(card.Excerpts) != 1 || card.Excerpts[0].Field != "tool_call" || len(card.Items) > 32 {
			t.Fatal("off-page approval", card)
		}
	}
	cards, err := st.Cards(read, session, 100, 1, nil)
	if err != nil || len(cards) != 1 {
		t.Fatal(err, len(cards))
	}
	c := cards[0]
	if len(c.Items) != 32 || c.NextItem != 32 || c.Revision != cp.Revision() || len(c.Waiting) != 1 || c.Waiting[0].ItemSeq != 36 || len(c.Excerpts) != 0 {
		t.Fatal("first page or pending question", c.NextItem, c.Waiting)
	}
	page, err := st.CardItems(read, session, id, c.Revision, c.NextItem)
	if err != nil || len(page.Items) != 4 || page.NextItem != 0 || page.Items[0].Seq != 33 || !bytes.Contains(page.Items[0].Item, []byte("call 33")) || len(page.Excerpts) != 1 || page.Excerpts[0].Item != 36 || page.Excerpts[0].Field != "tool_call" || bytes.Contains(page.Items[3].Item, []byte("details")) {
		t.Fatal("missing page or leaked body", err, page.Excerpts)
	}
	if err := tx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	ref := page.Excerpts[0].Source
	part, err := st.SessionSource(ctx, session, ref, 0, ref.End)
	if err != nil || string(part.Data) != arg {
		t.Fatal("approval bytes changed", err)
	}
	if _, err := st.SessionSource(ctx, uuid.New(), ref, 0, ref.End); !errors.Is(err, store.ErrSourceExpired) {
		t.Fatal("wrong session", err)
	}
	if _, _, err := st.AnswerTurnRequest(ctx, id, "9", choice("answer")); err != nil {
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
	for i, added := range []string{original, "끝", "!"} {
		var err error
		offset := []int64{0, 4096, 4099}[i]
		cp, err = st.SaveTurnCheckpoint(ctx, st.writer, cp, progress(uint64(i+1), uint64(i+1), []turnrecord.Change{textChange(offset, `"m"`, added)}))
		if err != nil {
			t.Fatal(err)
		}
		cards, err := st.Cards(ctx, session, 10, 1, nil)
		if err != nil || len(cards) != 1 || len(cards[0].Items) != 1 {
			t.Fatal(err)
		}
		c := cards[0]
		var shown struct{ Text string }
		if err := json.Unmarshal(c.Items[0].Item, &shown); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if shown.Text != original || len(c.Excerpts) != 0 {
				t.Fatal("lost inline text")
			}
		} else if shown.Text != original[:1023] || !utf8.ValidString(shown.Text) || len(c.Excerpts) != 1 || c.Excerpts[0].End != offset+int64(len(added)) {
			t.Fatal("invalid prefix", c.Excerpts)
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
		field, err := st.SessionSource(ctx, session, ref.Source, 0, ref.End)
		if err != nil || !bytes.Contains(field.Data, []byte(text)) {
			t.Fatal(ref, err)
		}
		if ref.Field == "failure.data" && !bytes.Contains(field.Data, []byte("9007199254740993")) {
			t.Fatal("rounded ID")
		}
		slice, err := st.SessionSource(ctx, session, ref.Source, 1, 21)
		if err != nil || !bytes.Equal(slice.Data, field.Data[1:21]) {
			t.Fatal(ref, err)
		}
		ref.Generation++
		if _, err := st.SessionSource(ctx, session, ref.Source, 0, ref.End); !errors.Is(err, store.ErrSourceExpired) {
			t.Fatal(err)
		}
	}
}

func TestCardLargeIdentifiers(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	turn := st.running(session)
	toolID := strings.Repeat("a", 65507)
	messageID := `"` + strings.Repeat("m", 80<<10) + `"`
	items := changesOf(
		turnrecord.Item{Seq: 1, Item: json.RawMessage(`{"type":"tool_call","id":"` + toolID + `"}`)},
		turnrecord.Item{Seq: 2, MessageID: messageID, Item: json.RawMessage(`{"type":"message","text":"ok"}`)},
	)
	cp, err := st.SaveTurnCheckpoint(ctx, st.writer, turn.Checkpoint, progress(2, 2, items))
	if err != nil {
		t.Fatal(err)
	}
	page, err := st.CardItems(ctx, session, turn.ID, cp.Revision(), 0)
	if err != nil || len(page.Items) != 2 || page.NextItem != 0 || !bytes.Contains(page.Items[0].Item, []byte(toolID)) || page.Items[1].MessageID != messageID {
		t.Fatal("large identifiers on the same page", err)
	}
}

func TestCardPagesAndMedia(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	turn := st.running(session)
	r := turnrecord.New()
	const count = 32
	for i := range count {
		if _, err := r.Add("tool.call", fmt.Sprintf(`{"id":"%d","title":"%s"}`, i, strings.Repeat("x", 4096))); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.Add("tool.call", `{"id":"file","title":"camera","content":[{"type":"image","data":"`+strings.Repeat("AAAA", 2048)+`"}]}`); err != nil {
		t.Fatal(err)
	}
	items, err := r.ChangedItems()
	if err != nil {
		t.Fatal(err)
	}
	cp, err := st.SaveTurnCheckpoint(ctx, st.writer, turn.Checkpoint, progress(count+1, count+1, items))
	if err != nil {
		t.Fatal(err)
	}
	first, err := st.CardItems(ctx, session, turn.ID, cp.Revision(), 0)
	if err != nil || first.NextItem != count || len(first.Items) != count {
		t.Fatal("full first page", first.NextItem, err)
	}
	for i, item := range first.Items {
		if item.Seq != i+1 || !bytes.Contains(item.Item, fmt.Appendf(nil, `"id":"%d"`, i)) {
			t.Fatal("out of order", i)
		}
	}
	exact, err := st.CardItems(ctx, session, turn.ID, cp.Revision(), 1)
	if err != nil || len(exact.Items) != count || exact.NextItem != 0 {
		t.Fatal("exactly one page remaining", err)
	}
	second, err := st.CardItems(ctx, session, turn.ID, cp.Revision(), first.NextItem)
	if err != nil || second.NextItem != 0 || len(first.Items)+len(second.Items) != count+1 || len(second.Excerpts) != 2 {
		t.Fatal("missing items or media", err)
	}
	last := second.Items[len(second.Items)-1]
	if last.Seq != count+1 || !bytes.Contains(last.Item, []byte("camera")) || bytes.Contains(last.Item, []byte("content")) {
		t.Fatal("lost title or partial image")
	}
	for _, ref := range second.Excerpts {
		got, err := st.SessionSource(ctx, session, ref.Source, 0, ref.End)
		if err != nil || ref.Item != last.Seq {
			t.Fatal(ref, err)
		}
		switch ref.Field {
		case "content":
			if !bytes.Contains(got.Data, []byte(`"data":6144`)) {
				t.Fatal(string(got.Data))
			}
		case "content.data":
			if !bytes.Equal(got.Data, make([]byte, 6144)) {
				t.Fatal(len(got.Data))
			}
		default:
			t.Fatal(ref)
		}
	}
}

func TestCardToolEdits(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	turn := st.running(session)
	record := turnrecord.New()
	cp := turn.Checkpoint
	log := `{"type":"text","text":"` + strings.Repeat("x", 8192) + `"}`
	for i, test := range []struct {
		content string
		noDiff  bool
	}{
		{log, true},
		{log + `,{"type":"diff","changes":[{"operation":"modify","path":"/app.ts"}]}`, false},
		{log + `,{"type":"diff","path":"a"}`, false},
		{`{"t\u0079pe":"d\u0069ff","path":"b"},` + log, false},
		{log + `,{"type":"diff","Type":"text","path":"c"}`, false},
		{log + `,{"type":"diff","type":"text","path":"d"}`, false},
		{log + `,{"type":"text","text":"<p>test output</p>"}`, true},
		{log + `,{"type":"text","text":"\u001b[31mgit diff <file>","meta":{"type":"diff"}}`, true},
		{log, true},
	} {
		kind := "tool.update"
		if i == 0 {
			kind = "tool.call"
		}
		if _, err := record.Add(kind, `{"id":"tool","status":"completed","content":[`+test.content+`]}`); err != nil {
			t.Fatal(err)
		}
		changes, err := record.ChangedItems()
		if err != nil {
			t.Fatal(err)
		}
		n := uint64(i + 1)
		cp, err = st.SaveTurnCheckpoint(ctx, st.writer, cp, progress(n, n, changes))
		if err != nil {
			t.Fatal(err)
		}
		record.MarkSaved()
		card, err := st.CardItems(ctx, session, turn.ID, cp.Revision(), 0)
		if err != nil || len(card.Excerpts) != 1 || card.Excerpts[0].NoDiff != test.noDiff {
			t.Fatalf("content %d: %+v, %v", i, card.Excerpts, err)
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

func TestFilesBehindPreviews(t *testing.T) {
	t.Parallel()
	st := open(t)
	session := st.session()
	turn := st.running(session)
	long := strings.Repeat("x", 9000)
	msg := `{"parts":[{"text":"` + long + `"},{"url":"/v1/files/a","mediaType":"image/png"}]}`
	storetest.Exec(t, st.database, `insert into turn_messages(turn_id,message) values ($1,$2::json)`, turn.ID, msg)
	st.request(turn.ID, st.writer, "tool.call", `{"id":"log","content":[{"type":"text","text":"`+long+`"}]}`,
		"tool.call", `{"id":"file","content":[{"type":"resource","resource":{"blob":"`+long+`"}}]}`,
		turnrecord.ApprovalRequested, `{"id":"1","options":[{"id":"yes"}],"tool_call":{"id":"log"}}`)
	cards, err := st.Cards(ctx, session, 10, 1, nil)
	if err != nil || len(cards) != 1 {
		t.Fatal(err)
	}
	refs := cards[0].Excerpts
	if len(refs) != 3 || !refs[0].Media || refs[1].Media || !refs[2].Media || bytes.Contains(cards[0].Message, []byte(long)) {
		t.Fatalf("unexpected previews %v", refs)
	}
	if sample := refs[1].Preview; !refs[1].NoDiff || sample == "" || len(sample) > 1024 || !strings.HasPrefix(long, sample) || !utf8.ValidString(sample) {
		t.Fatalf("unexpected log preview %q", sample)
	}
}
