package turnrecord

import (
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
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

// AppendStored restores an item for a writer. stored tells what the database
// has in its fields. Of their bodies the writer needs only the messages of a
// surface.
func (builder *Restorer) AppendStored(seq int, messageID string, header []byte, stored map[string]Stored, messages []byte) error {
	r := builder.record
	var values map[string]json.RawMessage
	var kind string
	if seq != len(r.items)+1 || json.Unmarshal(header, &values) != nil || json.Unmarshal(values["type"], &kind) != nil {
		return ErrConflict
	}
	delete(values, "type")
	it := &item{seq: seq, kind: kind}
	if err := it.identify(messageID); err != nil {
		return err
	}
	r.items = append(r.items, it)
	if kind == itemMessage || kind == itemThought {
		text, isText := stored["text"]
		content, isContent := stored["content"]
		if len(values) != 0 || isText == isContent {
			return ErrConflict
		}
		it.discarded = text.End + content.End
		if isContent {
			it.blocks, it.blockEnd = []json.RawMessage{}, content.End
		}
		return nil
	}
	it.fields, it.stored = values, stored
	if kind == itemSurface {
		delete(stored, "messages")
		values["messages"] = messages
		if err := it.restoreSurface(); err != nil {
			return err
		}
	}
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
			if !answers[request] || q.ItemSeq >= it.seq || q.Surface != surface || !q.isAnsweredBy(it) {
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
// request got. A writer reads only whether it shows one.
func (q Request) isAnsweredBy(it *item) bool {
	if _, ok := it.stored["answer"]; ok {
		return q.AnswerMessageID != ""
	}
	return q.matchesMessage(it.fields["answer"])
}

func (q Request) matchesApproval(it *item) bool {
	fields := it.fields
	if !q.Resolved {
		if fields["outcome"] != nil || fields["option_id"] != nil {
			return false
		}
		var expected map[string]json.RawMessage
		if json.Unmarshal(q.Question, &expected) != nil || expected == nil || expected["answer"] != nil || expected["answered_by"] != nil {
			return false
		}
		q.show(expected)
		return it.holds(expected)
	}
	if !q.isAnsweredBy(it) {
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

func (it *item) restoreContent(text, content json.RawMessage) error {
	if (text == nil) == (content == nil) {
		return errors.New("expected either text or content")
	}
	if content != nil {
		if err := json.Unmarshal(content, &it.blocks); err != nil {
			return err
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
