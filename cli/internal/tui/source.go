package tui

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"unicode/utf8"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	v1 "aviary/api/v1"
	"aviary/cli/internal/client"
)

type reading struct {
	seq, after, shown int
	lastPage          string
	revision          int64
	ref               v1.Excerpt
}

type sourceScreen struct {
	ctx     context.Context
	cancel  context.CancelFunc
	api     *client.Client
	session string
	choices []reading
	at      int
	offset  int64
	pending bool
	scroll  viewport.Model
}

func (s *chatScreen) readSources() tea.Cmd {
	var choices []reading
	for _, b := range slices.Backward(s.blocks) {
		for _, ref := range b.excerpts {
			choices = append(choices, reading{seq: b.seq, ref: ref})
		}
		if b.nextItem != 0 {
			choices = append(choices, reading{seq: b.seq, revision: b.revision, after: b.nextItem, ref: v1.Excerpt{Source: v1.Source{TurnID: b.id}}})
		}
	}
	if len(choices) == 0 {
		return told("No more items or fields to read.")
	}
	ctx, cancel := context.WithCancel(s.ctx)
	return push(&sourceScreen{ctx: ctx, cancel: cancel, api: s.env.api, session: s.session.ID, choices: choices, scroll: viewport.New()})
}

func (s *sourceScreen) close()        { s.cancel() }
func (s *sourceScreen) title() string { return "Turn details" }
func (s *sourceScreen) init() tea.Cmd { return nil }
func (s *sourceScreen) hints() []hint {
	return []hint{{"tab", "next field"}, {"enter", "read / continue"}, {"↑ ↓", "scroll"}, {"esc", "back"}}
}
func (s *sourceScreen) view(width, height int) string {
	c := s.choices[s.at]
	label := fmt.Sprintf("Turn %d · item %d · %s · %d/%d bytes", c.seq, c.ref.Item, c.ref.Field, s.offset, c.ref.End)
	if c.after != 0 {
		after := c.shown
		if after == 0 {
			after = c.after
		}
		label = fmt.Sprintf("Turn %d · items after %d", c.seq, after)
		if c.lastPage != "" {
			label += " · last page"
		}
	}
	if s.pending {
		label += " · reading…"
	}
	s.scroll.SetWidth(width)
	s.scroll.SetHeight(max(1, height-1))
	return cut(ansi.Strip(label), width) + "\n" + s.scroll.View()
}

type sourceRead struct {
	text   string
	offset int64
	page   v1.ItemPage
	err    error
}

func (s *sourceScreen) update(msg tea.Msg) tea.Cmd {
	c := s.choices[s.at]
	switch m := msg.(type) {
	case sourceRead:
		s.pending = false
		if m.err != nil {
			return refused(m.err)
		}
		s.offset = m.offset
		if c.after != 0 {
			for _, ref := range m.page.Excerpts {
				s.choices = append(s.choices, reading{seq: c.seq, ref: ref})
			}
			s.choices[s.at].shown = c.after
			if m.page.NextItem == 0 {
				s.choices[s.at].lastPage = m.text
			} else {
				s.choices[s.at].after = m.page.NextItem
			}
		}
		s.show(m.text)
	case tea.KeyPressMsg:
		if s.pending {
			return nil
		}
		switch shortcut(m) {
		case "tab", "shift+tab":
			step := 1
			if shortcut(m) == "shift+tab" {
				step = -1
			}
			s.at = (s.at + step + len(s.choices)) % len(s.choices)
			s.offset = 0
			s.show(s.choices[s.at].lastPage)
		case "enter":
			if c.lastPage != "" {
				return nil
			}
			s.pending = true
			start := s.offset
			return func() tea.Msg { return toMsg{s, s.read(c, start)} }
		default:
			var cmd tea.Cmd
			s.scroll, cmd = s.scroll.Update(m)
			return cmd
		}
	}
	return nil
}

func (s *sourceScreen) show(text string) {
	s.scroll.SetContent(ansi.Wrap(ansi.Strip(text), max(10, s.scroll.Width()-1), ""))
	s.scroll.GotoTop()
}

func (s *sourceScreen) read(c reading, start int64) sourceRead {
	if c.after != 0 {
		page, err := s.api.Items(s.ctx, s.session, c.ref.TurnID, c.revision, c.after)
		text, _ := json.MarshalIndent(page.Items, "", "  ")
		return sourceRead{text: string(text), page: page, err: err}
	}
	if start == c.ref.End {
		start = 0
	}
	end := start + min(16<<10, c.ref.End-start)
	var data bytes.Buffer
	if err := s.api.WriteSource(s.ctx, s.session, c.ref, start, end, &data); err != nil {
		return sourceRead{err: err}
	}
	if c.ref.Format == "binary" {
		return sourceRead{text: hex.Dump(data.Bytes()), offset: end}
	}
	b := data.Bytes()
	if end < c.ref.End {
		for i := 0; i < utf8.UTFMax-1 && len(b) > 0 && !utf8.Valid(b); i++ {
			b = b[:len(b)-1]
		}
	}
	if !utf8.Valid(b) || len(b) == 0 {
		return sourceRead{err: fmt.Errorf("invalid UTF-8 in %s", c.ref.Field)}
	}
	return sourceRead{text: string(b), offset: start + int64(len(b))}
}
