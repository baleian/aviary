package chat

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/a2aproject/a2a-go/v2/a2a"

	v1 "aviary/api/v1"
)

// RecordReader reads from the configured installation. Never forward
// credentials to URLs supplied by an agent.
type RecordReader interface {
	Items(context.Context, string, string, int64, int) (v1.ItemPage, error)
	WriteSource(context.Context, string, v1.Excerpt, int64, int64, io.Writer) error
}

func LinkedQuestion(m *a2a.Message) bool {
	if m != nil {
		for _, part := range m.Parts {
			if _, ok := part.Content.(a2a.URL); ok {
				return true
			}
		}
	}
	return false
}

func (t *turn) suffix(text string, skip *int64) {
	n := min(*skip, int64(len(text)))
	*skip -= n
	t.say(text[n:])
}

func (t *turn) snapshot(ctx context.Context, record any) error {
	encoded, err := json.Marshal(record)
	if err != nil {
		return err
	}
	var saved struct {
		v1.Turn
		MoreMessages bool `json:"more_messages"`
	}
	c := t.conversation
	if json.Unmarshal(encoded, &saved) != nil || saved.ID != string(t.task.ID) {
		return errors.New("unexpected turn snapshot")
	}
	page := v1.ItemPage{Items: saved.Items, Excerpts: saved.Excerpts, NextItem: saved.NextItem}
	skip := t.written
	after := 0
	said := false
	for {
		for i, raw := range page.Items {
			var item struct{ Type, Text string }
			if json.Unmarshal(raw, &item) != nil || item.Type != "message" {
				continue
			}
			if said && item.Text != "" {
				t.suffix("\n\n", &skip)
			}
			said = true
			var source *v1.Excerpt
			for _, ref := range page.Excerpts {
				if ref.Item == after+i+1 && ref.Field == "text" {
					source = &ref
					break
				}
			}
			if source == nil {
				t.suffix(item.Text, &skip)
				continue
			}
			start := min(skip, source.End)
			skip -= start
			if start == source.End {
				continue
			}
			if c.Records == nil || source.TurnID != saved.ID {
				return errors.New("missing reply source")
			}
			t.flushThought()
			if err := c.Records.WriteSource(ctx, c.Session, *source, start, source.End, t); err != nil {
				return err
			}
		}
		if page.NextItem == 0 || page.NextItem >= saved.LastMessageItem {
			return nil
		}
		// A running turn can change revision between pages. Read the
		// remaining messages at the question or terminal snapshot.
		if t.state == a2a.TaskStateWorking || t.state == a2a.TaskStateSubmitted {
			return nil
		}
		after = page.NextItem
		if !saved.MoreMessages {
			after = saved.LastMessageItem - 1
		}
		if saved.Revision == nil || c.Records == nil {
			return errors.New("missing reply page")
		}
		page, err = c.Records.Items(ctx, c.Session, saved.ID, *saved.Revision, after)
		if err != nil {
			return err
		}
	}
}

func (t *turn) Write(data []byte) (int, error) {
	c := t.conversation
	c.mu.Lock()
	defer c.mu.Unlock()
	n, err := c.Out.Write(data)
	t.written += int64(n)
	if n > 0 {
		c.midline = data[n-1] != '\n'
	}
	return n, err
}
