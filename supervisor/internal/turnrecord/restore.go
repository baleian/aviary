package turnrecord

import (
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
)

// Restore resumes a turn from its saved items in sequence order and
// its requests in the order they began. Both must come from the same save.
func Restore(items []Item, requests []Request) (*Record, error) {
	r := NewRestorer()
	r.record.items = make([]*item, 0, len(items))
	for i := range items {
		if err := r.Append(items[i]); err != nil {
			return nil, err
		}
	}
	return r.Finish(requests)
}

// A Restorer rebuilds indexes and message bodies as the database yields
// each item. The caller can release its rows after Append.
type Restorer struct {
	record *Record
}

func NewRestorer() *Restorer { return &Restorer{record: New()} }

func (builder *Restorer) Append(saved Item) error {
	r := builder.record
	if saved.Seq != len(r.items)+1 {
		return fmt.Errorf("missing turn item at position %d", len(r.items)+1)
	}
	if err := r.restoreItem(saved); err != nil {
		return fmt.Errorf("restore turn item %d: %w", saved.Seq, err)
	}
	return nil
}

// AppendFields restores directly from the verified bytes. In particular,
// a long text never makes a round trip through its JSON representation.
func (builder *Restorer) AppendFields(seq int, messageID string, header []byte, fields map[string]Field) error {
	r := builder.record
	if seq != len(r.items)+1 {
		return ErrConflict
	}
	it, err := decodeItem(seq, messageID, header, fields)
	if err != nil {
		return err
	}
	r.items = append(r.items, it)
	return r.index(it)
}

// Overlay and Snapshot are for readers of a complete display prefix.
// Question transitions require a fresh database snapshot.
func (builder *Restorer) Overlay(kind, data string) error {
	delta, err := builder.record.Add(kind, data)
	if err != nil {
		return err
	}
	if delta.Request != nil {
		return ErrConflict
	}
	return nil
}

func (builder *Restorer) Snapshot() ([]Item, error) {
	return builder.record.Snapshot()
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
			if json.Unmarshal(it.fields["request"], &request) != nil || json.Unmarshal(it.fields["surface"], &surface) != nil {
				return nil, fmt.Errorf("invalid surface answer at %d", it.seq)
			}
			q := r.requests[request]
			if !answers[request] || q.ItemSeq >= it.seq || q.Surface != surface || !q.matchesMessage(it.fields["answer"]) {
				return nil, conflict(request)
			}
			delete(answers, request)
		}
	}
	if len(answers) != 0 {
		return nil, errors.New("missing confirmed surface answer")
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
		if !q.matchesApproval(it.fields) {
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

func (q Request) matchesApproval(fields map[string]json.RawMessage) bool {
	if !q.Resolved {
		if fields["outcome"] != nil || fields["option_id"] != nil {
			return false
		}
		var expected map[string]json.RawMessage
		if json.Unmarshal(q.Question, &expected) != nil || expected == nil || expected["answer"] != nil || expected["answered_by"] != nil {
			return false
		}
		q.show(expected)
		return maps.EqualFunc(expected, fields, sameValue)
	}
	if !q.matchesMessage(fields["answer"]) {
		return false
	}
	if q.Cancelled {
		return sameValue(fields["outcome"], json.RawMessage(`"cancelled"`)) && fields["option_id"] == nil
	}
	var option string
	return sameValue(fields["outcome"], json.RawMessage(`"selected"`)) && json.Unmarshal(fields["option_id"], &option) == nil && option != ""
}

// The saved fields already include the effects of updates and answers.
// Rebuild the indexes without applying any of those events again.
func (r *Record) restoreItem(saved Item) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(saved.Item, &fields); err != nil {
		return err
	}
	var kind string
	if err := json.Unmarshal(fields["type"], &kind); err != nil {
		return err
	}
	delete(fields, "type")
	it := r.begin(kind)
	if err := it.identify(saved.MessageID); err != nil {
		return err
	}
	if kind == itemMessage || kind == itemThought {
		return it.restoreContent(fields["text"], fields["content"])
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
	case itemMessage, itemThought:
		return nil
	case itemToolCall:
		return it.indexByID(r.tools)
	case itemSurface:
		return it.indexByID(r.surfaces)
	case itemPlan:
		if r.plan != nil {
			return errors.New("duplicate plan")
		}
		r.plan = it
	case itemApproval, itemMcpUnsupported, itemAnswer:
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

func (it *item) restoreContent(text, content json.RawMessage) error {
	if (text == nil) == (content == nil) {
		return errors.New("expected either text or content")
	}
	if content != nil {
		if err := json.Unmarshal(content, &it.blocks); err != nil {
			return err
		}
		for _, block := range it.blocks {
			line, _ := splitBlock(block)
			it.blockEnd += int64(len(line) + 1)
		}
		if len(it.blocks) == 0 {
			return errors.New("empty content")
		}
		return nil
	}
	s, err := jsontext.AppendUnquote(nil, text)
	if err != nil {
		return err
	}
	it.text = s
	return nil
}

func (it *item) restoreSurface() error {
	if err := json.Unmarshal(it.fields["messages"], &it.messages); err != nil {
		return err
	}
	if len(it.messages) == 0 {
		return errors.New("surface without messages")
	}
	if asked := it.fields["asked"]; asked != nil {
		if err := json.Unmarshal(asked, &it.asked); err != nil {
			return err
		}
	}
	delete(it.fields, "messages")
	delete(it.fields, "asked")
	return nil
}
