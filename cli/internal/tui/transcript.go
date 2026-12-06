package tui

import (
	"encoding/json"
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/charmbracelet/x/ansi"

	v1 "aviary/api/v1"
)

// item is an item of a turn, as the API and the activity extension tell it:
// what the agent said, thought or did.
type item struct {
	Type     string          `json:"type"`
	Text     string          `json:"text"`
	ID       string          `json:"id"`
	Title    string          `json:"title"`
	Kind     string          `json:"kind"`
	Status   string          `json:"status"`
	Output   json.RawMessage `json:"output"`
	Outcome  string          `json:"outcome"`
	OptionID string          `json:"option_id"`
	ToolCall struct {
		Title string `json:"title"`
	} `json:"tool_call"`
	Options []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"options"`
	Entries []struct {
		Content string `json:"content"`
		Status  string `json:"status"`
	} `json:"entries"`
	Servers []struct {
		Name string `json:"name"`
	} `json:"servers"`
}

// turnBlock is a turn as a transcript shows it: the message that began it,
// what the agent said and did, and how it ended.
type turnBlock struct {
	id  string
	seq int
	// sender is the name of who sent the message, and issuer and subject
	// who that is, where callers sign in.
	sender, issuer, subject string
	// said is the text of the message, and others counts its parts that
	// are not text.
	said   string
	others int
	items  []item
	state  string
	// why is why the turn failed.
	why string
	// forgotten says what of the turn the agent no longer remembers.
	forgotten string
	// by is the stream whose task told the turn last: another stream of the
	// same task does not change it, so that no event counts twice.
	by *stream
	// shown is the turn as last rendered, in shownWidth cells, until the
	// turn changes.
	shown      string
	shownWidth int
	changed    bool
}

// blockOf returns the turn as a transcript shows it.
func blockOf(turn v1.Turn) *turnBlock {
	b := &turnBlock{id: turn.ID, seq: turn.Seq, state: turn.State, changed: true}
	if turn.Sender != nil {
		b.sender, b.issuer, b.subject = turn.Sender.Name, turn.Sender.Issuer, turn.Sender.Subject
	}
	var message a2a.Message
	if json.Unmarshal(turn.Message, &message) == nil {
		b.said, b.others = textOf(&message)
	}
	for _, encoded := range turn.Items {
		var it item
		if json.Unmarshal(encoded, &it) == nil {
			b.items = append(b.items, it)
		}
	}
	if turn.Failure != nil {
		if b.why = turn.Failure.Message; b.why == "" {
			b.why = turn.Failure.Reason
		}
	}
	switch {
	case turn.ForgottenAt == nil:
	case turn.ForgottenAfter != "":
		b.forgotten = "the agent remembers this turn only up to approval request " + turn.ForgottenAfter
	default:
		b.forgotten = "the agent no longer remembers this turn"
	}
	return b
}

// textOf returns the text of a message's parts, and how many of its parts
// are not text.
func textOf(message *a2a.Message) (string, int) {
	var texts []string
	others := 0
	for _, part := range message.Parts {
		if text := part.Text(); text != "" {
			texts = append(texts, text)
		} else {
			others++
		}
	}
	return strings.Join(texts, "\n"), others
}

// render renders the turn in width cells.
func (b turnBlock) render(width int) string {
	wrap := func(text string, indent int) string {
		return lipgloss.NewStyle().Width(max(width-indent, 10)).Render(text)
	}
	indented := func(text string, by int) string {
		lines := strings.Split(text, "\n")
		for i, line := range lines {
			lines[i] = strings.Repeat(" ", by) + line
		}
		return strings.Join(lines, "\n")
	}
	var lines []string
	who := "›"
	if b.sender != "" {
		who = b.sender + " ›"
	}
	said := b.said
	if b.others > 0 {
		said += mutedStyle.Render(fmt.Sprintf(" [%d more parts]", b.others))
	}
	// The lines of the message line up after who sent it.
	inset := ansi.StringWidth(who) + 1
	for i, line := range strings.Split(wrap(said, inset), "\n") {
		if i == 0 {
			lines = append(lines, titleStyle.Render(who)+" "+headingStyle.Render(line))
		} else {
			lines = append(lines, strings.Repeat(" ", inset)+headingStyle.Render(line))
		}
	}
	saidAny := false
	for _, it := range b.items {
		switch it.Type {
		case "message":
			if strings.TrimSpace(it.Text) == "" {
				continue
			}
			if saidAny {
				lines = append(lines, "")
			}
			lines = append(lines, indented(wrap(strings.TrimSpace(it.Text), 2), 2))
			saidAny = true
		case "thought":
			lines = append(lines, "  "+mutedStyle.Italic(true).Render(cut("∴ "+oneLine(it.Text), width-2)))
		case "tool_call":
			title := it.Title
			if title == "" {
				title = it.Kind
			}
			lines = append(lines, "  "+toolMark(it.Status)+" "+cut(title, width-6))
			if output := outputOf(it.Output); output != "" {
				lines = append(lines, "    "+mutedStyle.Render(cut("⎿ "+oneLine(output), width-6)))
			}
		case "plan":
			done := 0
			for _, entry := range it.Entries {
				if entry.Status == "completed" {
					done++
				}
			}
			lines = append(lines, "  "+keyStyle.Render("☰")+mutedStyle.Render(fmt.Sprintf(" plan: %d of %d steps done", done, len(it.Entries))))
		case "approval":
			answer := it.Outcome
			for _, option := range it.Options {
				if option.ID == it.OptionID {
					answer = option.Name
				}
			}
			if answer == "" {
				answer = "waits for an answer"
			}
			lines = append(lines, "  "+warnStyle.Render("?")+" "+cut(it.ToolCall.Title+mutedStyle.Render(" → "+answer), width-4))
		case "mcp_unsupported":
			for _, server := range it.Servers {
				lines = append(lines, "  "+warnStyle.Render("!")+mutedStyle.Render(" the harness cannot use the MCP server "+server.Name))
			}
		}
	}
	// A turn that runs has the line above the input.
	switch b.state {
	case v1.TurnQueued:
		lines = append(lines, "  "+mutedStyle.Render("◌ queued"))
	case v1.TurnCancelled:
		lines = append(lines, "  "+warnStyle.Render("■ cancelled"))
	case v1.TurnFailed:
		lines = append(lines, "  "+errorStyle.Render(cut("✗ failed: "+b.why, width-2)))
	case v1.TurnExpired:
		lines = append(lines, "  "+mutedStyle.Render("expired in the queue"))
	}
	if b.forgotten != "" {
		lines = append(lines, "  "+warnStyle.Render("⚠ "+b.forgotten))
	}
	return strings.Join(lines, "\n")
}

// toolMark marks a tool call by its status.
func toolMark(status string) string {
	switch status {
	case "completed":
		return goodStyle.Render("⏺")
	case "failed":
		return errorStyle.Render("⏺")
	}
	return warnStyle.Render("⏺")
}

// outputOf returns a tool call's output as text: the text in it, or else
// its JSON.
func outputOf(output json.RawMessage) string {
	if len(output) == 0 {
		return ""
	}
	var value any
	if json.Unmarshal(output, &value) == nil {
		if text := strings.TrimSpace(textIn(value)); text != "" {
			return text
		}
	}
	return strings.TrimSpace(string(output))
}

// textIn returns the text in a tool's output as the harnesses give it: a
// string, a field such as output or stdout of an object, or the texts of a
// list of content blocks.
func textIn(value any) string {
	switch value := value.(type) {
	case string:
		return value
	case map[string]any:
		for _, field := range []string{"output", "formatted_output", "aggregated_output", "stdout", "content", "text", "result", "stderr", "error"} {
			if text := textIn(value[field]); strings.TrimSpace(text) != "" {
				return text
			}
		}
	case []any:
		var texts []string
		for _, each := range value {
			if text := textIn(each); strings.TrimSpace(text) != "" {
				texts = append(texts, text)
			}
		}
		return strings.Join(texts, "\n")
	}
	return ""
}

// renderBlocks renders the turns, oldest first, in width cells. It renders
// again only the turns that changed.
func renderBlocks(blocks []*turnBlock, width int) string {
	rendered := make([]string, len(blocks))
	for i, b := range blocks {
		if b.changed || b.shownWidth != width {
			b.shown, b.shownWidth, b.changed = b.render(width), width, false
		}
		rendered[i] = b.shown
	}
	return strings.Join(rendered, "\n\n")
}
