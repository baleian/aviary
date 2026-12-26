package turnrecord

import (
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
)

// ErrPartial means that a value that can still change is not whole, so that
// no event can be added to the items.
var ErrPartial = errors.New("only a part of the turn")

// Restore resumes a turn from its saved items in sequence order and
// its requests in the order they began. Both must come from the same save.
func Restore(items []Item, requests []Request) (*Record, error) {
	if !Continues(items) {
		return nil, ErrPartial
	}
	r := &Restorer{record: New()}
	for _, item := range items {
		if err := r.Append(item); err != nil {
			return nil, err
		}
	}
	return r.Finish(requests)
}

// Preview goes on from the items of a page without the turn's requests, so no
// event that opens or closes one can be added.
func Preview(items []Item) (*Record, error) {
	r := New()
	for _, item := range items {
		if err := r.restoreItem(item); err != nil {
			return nil, err
		}
	}
	if !Continues(items) {
		return nil, ErrPartial
	}
	r.MarkSaved()
	return r, nil
}

// A Restorer rebuilds the record of a writer as the database yields each
// item. It keeps no more of them than Release does.
type Restorer struct {
	record *Record
	writes bool
}

func NewRestorer() *Restorer { return &Restorer{record: New(), writes: true} }

// Append adds the next item. That of a surface has to be whole.
func (builder *Restorer) Append(saved Item) error {
	r := builder.record
	if saved.Seq != len(r.items)+1 {
		return fmt.Errorf("missing turn item at position %d", len(r.items)+1)
	}
	if err := r.restoreItem(saved); err != nil {
		return fmt.Errorf("restore turn item %d: %w", saved.Seq, err)
	}
	if builder.writes {
		r.items[saved.Seq-1].release()
	}
	return nil
}

// Finish validates the requests against their items before allowing edits.
func (builder *Restorer) Finish(requests []Request) (*Record, error) {
	r := builder.record
	waited := make(map[int]bool)
	answers := make(map[string]bool)
	for _, a := range requests {
		if r.requests[a.ID] != nil {
			return nil, fmt.Errorf("duplicate request %q", a.ID)
		}
		if err := r.restoreRequest(a); err != nil {
			return nil, fmt.Errorf("restore request %q: %w", a.ID, err)
		}
		if a.Surface != "" {
			waited[a.ItemSeq] = true
			if a.Resolved && !a.Cancelled {
				answers[a.ID] = true
			}
		}
	}
	for _, it := range r.items {
		switch it.kind {
		case itemApproval:
			id, err := itemID(it.fields)
			if err != nil || r.requests[id] == nil || r.requests[id].ItemSeq != it.seq {
				return nil, fmt.Errorf("unmatched approval at %d", it.seq)
			}
		case itemSurface:
			if it.asked != waited[it.seq] {
				return nil, fmt.Errorf("inconsistent wait on surface at %d", it.seq)
			}
		case itemAnswer:
			var request, surface string
			if json.Unmarshal(it.fields["request"].JSON, &request) != nil || json.Unmarshal(it.fields["surface"].JSON, &surface) != nil {
				return nil, fmt.Errorf("invalid surface answer at %d", it.seq)
			}
			q := r.requests[request]
			if !answers[request] || q.ItemSeq >= it.seq || q.Surface != surface || !q.isAnsweredBy(it) {
				return nil, conflict(request)
			}
			delete(answers, request)
		}
	}
	if len(answers) != 0 {
		return nil, errors.New("missing confirmed surface answer")
	}
	if builder.writes {
		r.Release()
	}
	r.MarkSaved()
	return r, nil
}

func (r *Record) restoreRequest(q Request) error {
	if q.ID == "" || q.ItemSeq < 1 || q.ItemSeq > len(r.items) || q.Cancelled && !q.Resolved {
		return conflict(q.ID)
	}
	if q.Resolved && (q.OptionID != "" || q.Reply != nil || q.Question != nil) {
		return conflict(q.ID)
	}
	if !q.Resolved || q.Cancelled && q.Surface != "" {
		if !q.matchesMessage(q.Message) || !q.Answered() && (q.Message != nil || q.By != nil) {
			return conflict(q.ID)
		}
	} else if q.Message != nil || q.By != nil {
		return conflict(q.ID)
	}
	if q.Pending() {
		if err := q.Answer.Validate(); err != nil {
			return err
		}
	}
	it := r.items[q.ItemSeq-1]
	id, err := itemID(it.fields)
	if err != nil {
		return err
	}
	if q.Surface != "" {
		if it.kind != itemSurface || id != q.Surface || !it.asked || q.Question != nil || q.OptionID != "" {
			return conflict(q.ID)
		}
	} else {
		if it.kind != itemApproval || id != q.ID || q.Reply != nil {
			return conflict(q.ID)
		}
		if !q.matchesApproval(it) {
			return conflict(q.ID)
		}
	}
	r.addRequest(q)
	return nil
}

func (q Request) matchesMessage(message json.RawMessage) bool {
	if message == nil {
		return q.AnswerMessageID == ""
	}
	id, err := messageID(message)
	return err == nil && id == q.AnswerMessageID
}

// isAnsweredBy reports whether the item shows the answer that the resolved
// request got, as far as the item has it.
func (q Request) isAnsweredBy(it *item) bool {
	answer, held := it.fields["answer"]
	if _, stored := it.stored["answer"]; stored || answer.Bodies != nil {
		return q.AnswerMessageID != ""
	}
	if !held {
		return q.AnswerMessageID == ""
	}
	return q.matchesMessage(answer.JSON)
}

func (q Request) matchesApproval(it *item) bool {
	outcome, option := string(it.fields["outcome"].JSON), it.fields["option_id"].JSON
	if !q.Resolved {
		if outcome != "" || option != nil {
			return false
		}
		data, bodies, err := EventBodies(q.Question)
		if err != nil {
			return false
		}
		asked := &item{}
		if asked.fields, err = valuesOf(data, bodies); err != nil || asked.fields["answer"].JSON != nil || asked.fields["answered_by"].JSON != nil {
			return false
		}
		q.show(asked, q.Seq)
		return it.holds(asked.fields)
	}
	if !q.isAnsweredBy(it) {
		return false
	}
	if q.Cancelled {
		return outcome == `"cancelled"` && option == nil
	}
	var chosen string
	return outcome == `"selected"` && json.Unmarshal(option, &chosen) == nil && chosen != ""
}

// The saved fields already include the effects of updates and answers.
// Rebuild the indexes without applying any of those events again.
func (r *Record) restoreItem(saved Item) error {
	fields, err := valuesOf(saved.Item, saved.Bodies)
	if err != nil {
		return err
	}
	var kind string
	if err := json.Unmarshal(fields["type"].JSON, &kind); err != nil {
		return err
	}
	delete(fields, "type")
	it := r.begin(kind)
	if err := it.identify(saved.MessageID); err != nil {
		return err
	}
	if kind == itemMessage || kind == itemThought {
		return it.restoreContent(fields)
	}
	it.fields = fields
	if kind == itemSurface {
		if err := it.restoreSurface(); err != nil {
			return err
		}
	}
	return r.index(it)
}

func (it *item) identify(id string) error {
	if it.kind != itemMessage && it.kind != itemThought {
		if id != "" {
			return fmt.Errorf("unexpected message ID on %s", it.kind)
		}
		return nil
	}
	it.messageID = json.RawMessage(id)
	if id != "" && id != "null" {
		if _, err := jsontext.AppendUnquote(nil, it.messageID); err != nil {
			return fmt.Errorf("invalid message ID: %w", err)
		}
	}
	return nil
}

func (r *Record) index(it *item) error {
	switch it.kind {
	case itemToolCall:
		return it.indexByID(r.tools)
	case itemSurface:
		return it.indexByID(r.surfaces)
	case itemPlan:
		if r.plan != nil {
			return errors.New("duplicate plan")
		}
		r.plan = it
	case itemApproval, itemMcpUnsupported, itemSubagent, itemAnswer:
	default:
		return fmt.Errorf("unknown item type %q", it.kind)
	}
	return nil
}

func (it *item) indexByID(index map[string]*item) error {
	id, err := itemID(it.fields)
	if err != nil {
		return err
	}
	if index[id] != nil {
		return fmt.Errorf("duplicate %s %q", it.kind, id)
	}
	index[id] = it
	return nil
}

func (it *item) restoreContent(fields map[string]Value) error {
	text, isText := fields["text"]
	content, isContent := fields["content"]
	if len(fields) != 1 || isText == isContent {
		return errors.New("expected either text or content")
	}
	if isContent {
		var blocks []json.RawMessage
		if err := json.Unmarshal(content.JSON, &blocks); err != nil {
			return err
		}
		if len(blocks) == 0 {
			return errors.New("empty content")
		}
		it.content = &content
		return nil
	}
	head, err := jsontext.AppendUnquote(nil, text.JSON)
	if err != nil {
		return err
	}
	if len(text.Bodies) != 1 || text.Bodies[0].End < int64(len(head)) {
		return errors.New("a text without its body")
	}
	it.said = &speech{body: text.Bodies[0].ID, head: head, saved: text.Bodies[0].End}
	if int64(len(head)) == it.said.saved {
		it.said.text = head
	} else {
		it.said.gone = it.said.saved
	}
	return nil
}

func (it *item) restoreSurface() error {
	messages := it.fields["messages"]
	if messages.Bodies != nil {
		return ErrPartial
	}
	if err := json.Unmarshal(messages.JSON, &it.messages); err != nil {
		return err
	}
	if len(it.messages) == 0 {
		return errors.New("surface without messages")
	}
	if asked := it.fields["asked"].JSON; asked != nil {
		if err := json.Unmarshal(asked, &it.asked); err != nil {
			return err
		}
	}
	delete(it.fields, "asked")
	return nil
}
