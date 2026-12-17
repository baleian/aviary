package events

import (
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
)

// RestoreRecord resumes a turn from its saved items in sequence order and
// its requests in the order they began. Both must come from the same save.
func RestoreRecord(items []ItemChange, requests []Asked) (*Record, error) {
	r := NewRecord()
	r.items = make([]*item, 0, len(items))
	for i, saved := range items {
		if saved.Seq != i+1 {
			return nil, fmt.Errorf("turn item %d at position %d", saved.Seq, i+1)
		}
		if err := r.restoreItem(saved); err != nil {
			return nil, fmt.Errorf("restore turn item %d: %w", saved.Seq, err)
		}
	}
	for _, a := range requests {
		if r.requests[a.ID] != nil {
			return nil, fmt.Errorf("duplicate request %q", a.ID)
		}
		if err := r.restoreRequest(a); err != nil {
			return nil, fmt.Errorf("restore request %q: %w", a.ID, err)
		}
	}
	r.MarkSaved()
	return r, nil
}

func (r *Record) restoreRequest(a Asked) error {
	if a.Surface == "" {
		if approval := r.approvals[a.ID]; approval == nil || approval.seq != a.ItemSeq || a.Reply != nil {
			return errors.New("no matching approval")
		}
	} else if surface := r.surfaces[a.Surface]; surface == nil || surface.seq != a.ItemSeq || !surface.asked || a.Answer != "" {
		return fmt.Errorf("no matching wait on surface %q", a.Surface)
	}
	if !a.Resolved {
		id, requestID := a.ID, ""
		if a.Surface != "" {
			id, requestID = a.Surface, a.ID
		}
		var request struct{ ID, Request string }
		if err := json.Unmarshal(a.Request, &request); err != nil {
			return err
		}
		if request.ID != id || request.Request != requestID {
			return errors.New("request IDs do not match")
		}
	}
	r.addRequest(a)
	return nil
}

// The saved fields already include the effects of updates and answers.
// Rebuild the indexes without applying any of those events again.
func (r *Record) restoreItem(saved ItemChange) error {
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
	if kind == itemMessage || kind == itemThought {
		it.messageID = json.RawMessage(saved.MessageID)
		if saved.MessageID != "" && saved.MessageID != "null" {
			if _, err := jsontext.AppendUnquote(nil, it.messageID); err != nil {
				return fmt.Errorf("invalid message ID: %w", err)
			}
		}
		return it.restoreContent(fields)
	}
	if saved.MessageID != "" {
		return fmt.Errorf("unexpected message ID on %s", kind)
	}
	it.fields = fields
	switch kind {
	case itemToolCall:
		return it.indexByID(r.tools)
	case itemApproval:
		return it.indexByID(r.approvals)
	case itemSurface:
		if err := it.restoreSurface(); err != nil {
			return err
		}
		return it.indexByID(r.surfaces)
	case itemPlan:
		if r.plan != nil {
			return errors.New("duplicate plan")
		}
		r.plan = it
	case itemMcpUnsupported, itemAnswer:
	default:
		return fmt.Errorf("unknown item type %q", kind)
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

func (it *item) restoreContent(fields map[string]json.RawMessage) error {
	text, content := fields["text"], fields["content"]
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
	it.text.Write(s)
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
