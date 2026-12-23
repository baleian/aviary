package tui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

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
	Input    json.RawMessage `json:"input"`
	Content  []content       `json:"content"`
	Output   json.RawMessage `json:"output"`
	Answer   json.RawMessage `json:"answer"`
	Outcome  string          `json:"outcome"`
	OptionID string          `json:"option_id"`
	// AnsweredBy is who answered an approval, where callers sign in.
	AnsweredBy *v1.Sender `json:"answered_by"`
	ToolCall   toolCall   `json:"tool_call"`
	Options    []struct {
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
	// marked is the text of a message as Markdown, in markedWidth cells,
	// for markedText.
	marked      string
	markedText  string
	markedWidth int
}

// view is how a transcript is drawn.
type view struct {
	width int
	// full shows every thought, tool call and plan entry in full.
	full bool
	// agent is the name that heads what the agent does in a turn.
	agent string
	// reader, if not empty, is whose answer an approval request waits for,
	// such as "carol's", as the screen does not answer it.
	reader string
}

// fullLines is how many lines of a tool call's input or output the full view
// shows.
const fullLines = 12

// turnBlock is a turn as a transcript shows it: the message that began it,
// what the agent said and did, and how it ended.
type turnBlock struct {
	revision int64
	nextItem int
	excerpts []v1.Excerpt
	id       string
	seq      int
	// note, if not empty, makes the block a line that the screen adds
	// between the turns, not a turn.
	note string
	// sender is the name of who sent the message, and issuer and subject
	// who that is, where callers sign in.
	sender, issuer, subject string
	// said is the text of the message, and others names its parts that are
	// not text.
	said   string
	others []string
	items  []item
	state  string
	// why is why the turn failed.
	why        string
	execution  string
	incomplete bool
	waiting    bool
	// cancelledBy is the name of who cancelled the turn, if known.
	cancelledBy string
	// created, started and ended are when the turn was queued, began and
	// ended, where known, and used is the tokens that it used.
	created, started, ended time.Time
	used                    int64
	// forgotten says what of the turn the agent no longer remembers.
	forgotten string
	// seen is when the screen first had the turn.
	seen time.Time
	// by is the stream whose task told the turn last: another stream of the
	// same task does not change it, so that no event counts twice.
	by *stream
	// shown is the turn as last rendered, as shownView says, until the turn
	// changes.
	shown     string
	shownView view
	changed   bool
}

// blockOf returns the turn as a transcript shows it.
func blockOf(turn v1.Turn) *turnBlock {
	b := &turnBlock{id: turn.ID, seq: turn.Seq, state: turn.State, execution: turn.Execution, incomplete: turn.Incomplete, waiting: turn.Waiting, changed: true}
	b.excerpts = turn.Excerpts
	if turn.Revision != nil {
		b.revision, b.nextItem = *turn.Revision, turn.NextItem
	}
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
	b.created = turn.CreatedAt
	if turn.StartedAt != nil {
		b.started = *turn.StartedAt
	}
	if turn.EndedAt != nil {
		b.ended = *turn.EndedAt
	}
	if turn.Usage != nil {
		b.used = turn.Usage.TotalTokens
	}
	if turn.Failure != nil {
		if b.why = turn.Failure.Message; b.why == "" {
			b.why = turn.Failure.Reason
		}
	}
	if turn.CancelledBy != nil {
		b.cancelledBy = " by " + senderName(*turn.CancelledBy)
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

// textOf returns the text of a message's parts, which follow each other as
// the sender typed them, and a name for each of its other parts that the
// text before it does not mention: the name of the file that it names or
// carries, or else its media type.
func textOf(message *a2a.Message) (string, []string) {
	var said strings.Builder
	var others []string
	for _, part := range message.Parts {
		switch {
		case part.Text() != "":
			said.WriteString(part.Text())
		case part.Filename != "" && strings.HasSuffix(said.String(), "@"+escaped(part.Filename)) ||
			part.Filename != "" && strings.HasSuffix(said.String(), "/"+escaped(part.Filename)):
			// The text mentions the file right before it.
		case part.Filename != "":
			others = append(others, part.Filename)
		case part.MediaType != "":
			others = append(others, part.MediaType)
		default:
			others = append(others, "data")
		}
	}
	return said.String(), others
}

// render renders the turn as the view says.
func (b *turnBlock) render(v view) string {
	if b.note != "" {
		return mutedStyle.Render(cut(b.note, v.width))
	}
	width := v.width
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
	if len(b.others) > 0 {
		said += mutedStyle.Render(" [" + strings.Join(b.others, ", ") + "]")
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
	// previous is the kind of the item before, which a thought or a message
	// that follows a tool call or a message is set apart from.
	previous := ""
	for i := range b.items {
		it := &b.items[i]
		if it.Type == "message" && strings.TrimSpace(it.Text) == "" && len(it.Content) == 0 {
			continue
		}
		if previous == "" && v.agent != "" && (it.Type == "message" || it.Type == "thought" || it.Type == "tool_call") {
			lines = append(lines, "  "+mutedStyle.Render("◆ "+cut(v.agent, width-4)))
		}
		if (it.Type == "message" || it.Type == "thought") && (previous == "tool_call" || previous == "message") {
			lines = append(lines, "")
		}
		previous = it.Type
		if (it.Type == "message" || it.Type == "thought") && len(it.Content) > 0 {
			lines = append(lines, blockLines(it.Content, width)...)
			continue
		}
		switch it.Type {
		case "message":
			// A message that is still being said is plain until it is whole.
			if saying := !ended(b.state) && i == len(b.items)-1; saying {
				lines = append(lines, indented(wrap(strings.TrimSpace(it.Text), 2), 2))
			} else {
				lines = append(lines, indented(it.markdown(width-2), 2))
			}
		case "thought":
			if v.full {
				lines = append(lines, indented(mutedStyle.Italic(true).Render(wrap("∴ "+strings.TrimSpace(it.Text), 2)), 2))
			} else {
				lines = append(lines, "  "+mutedStyle.Italic(true).Render(cut("∴ "+oneLine(it.Text), width-2)))
			}
		case "tool_call":
			title := it.Title
			if title == "" {
				title = it.Kind
			}
			lines = append(lines, "  "+toolMark(it.Status, ended(b.state))+" "+cut(title, width-6))
			if v.full {
				lines = append(lines, detail("in", inputText(it.Input), width)...)
				lines = append(lines, contentLines(it.Content, outputOf(it.Output), width)...)
				lines = append(lines, detail("out", outputOf(it.Output), width)...)
			} else if diffs := changes(it.Content); len(diffs) > 0 {
				for _, diff := range diffs {
					lines = append(lines, "    "+mutedStyle.Render(cut("└ "+diff, width-6)))
				}
			} else if output := outputOf(it.Output); output != "" {
				lines = append(lines, "    "+mutedStyle.Render(cut("└ "+oneLine(output), width-6)))
			}
		case "plan":
			done := 0
			for _, entry := range it.Entries {
				if entry.Status == "completed" {
					done++
				}
			}
			lines = append(lines, "  "+keyStyle.Render("☰")+mutedStyle.Render(fmt.Sprintf(" plan: %d of %d steps done", done, len(it.Entries))))
			if v.full {
				for _, entry := range it.Entries {
					lines = append(lines, "    "+planMark(entry.Status)+" "+cut(oneLine(entry.Content), width-8))
				}
			}
		case "approval":
			answer := it.Outcome
			for _, option := range it.Options {
				if option.ID == it.OptionID {
					answer = option.Name
				}
			}
			if answer == "" && (it.Answer != nil || it.AnsweredBy != nil) {
				answer = "answer received"
			} else if answer == "" && (!b.waiting || b.execution != "" || ended(b.state)) {
				answer = "closed"
			} else if answer == "" && v.reader != "" {
				answer = "waits for " + v.reader + " answer"
			} else if answer == "" {
				answer = "waits for an answer"
			}
			if it.AnsweredBy != nil {
				answer += " · " + senderName(*it.AnsweredBy)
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
	case v1.TurnCompleted:
		if took := b.took(); took != "" {
			lines = append(lines, "  "+mutedStyle.Render("✓ "+took))
		}
	case v1.TurnCancelled:
		lines = append(lines, "  "+warnStyle.Render("■ cancelled")+mutedStyle.Render(b.cancelledBy+b.tookAfter()))
	case v1.TurnFailed:
		lines = append(lines, "  "+errorStyle.Render(cut("✗ failed: "+b.why, width-2))+mutedStyle.Render(b.tookAfter()))
	case v1.TurnExpired:
		lines = append(lines, "  "+mutedStyle.Render("expired in the queue"+b.tookAfter()))
	}
	if notice := v1.ExecutionNotice(b.execution); notice != "" {
		if b.state != v1.TurnFailed && b.why != "" {
			notice += " " + b.why
		}
		lines = append(lines, warnStyle.Width(width-2).Render("⚠ "+notice))
	}
	if len(b.excerpts) > 0 || b.nextItem != 0 {
		lines = append(lines, mutedStyle.Render("  Preview · ctrl+r to read more"))
	}
	if b.incomplete {
		lines = append(lines, warnStyle.Render("⚠ The saved history is incomplete."))
	}
	if b.forgotten != "" {
		lines = append(lines, "  "+warnStyle.Render("⚠ "+b.forgotten))
	}
	return strings.Join(lines, "\n")
}

// markdown returns the message's text as Markdown in width cells, rendered
// again only when the text or the width changes.
func (it *item) markdown(width int) string {
	if it.marked == "" || it.markedText != it.Text || it.markedWidth != width {
		it.marked, it.markedText, it.markedWidth = markdown(strings.TrimSpace(it.Text), width), it.Text, width
	}
	return it.marked
}

// planMark marks a plan entry by its status.
func planMark(status string) string {
	switch status {
	case "completed":
		return goodStyle.Render("✓")
	case "in_progress":
		return warnStyle.Render("◐")
	}
	return mutedStyle.Render("○")
}

type toolCall struct {
	Title   string          `json:"title"`
	Kind    string          `json:"kind"`
	Input   json.RawMessage `json:"input"`
	Content []content       `json:"content"`
}

// content is an entry of what a tool call does, as the runner tells it: a
// content block such as text, a diff, or a terminal. A message or a thought
// holds the blocks that are not text as such entries too.
type content struct {
	Type       string `json:"type"`
	Text       string `json:"text"`
	Path       string `json:"path"`
	OldText    string `json:"old_text"`
	NewText    string `json:"new_text"`
	Changes    []struct{ Operation, Path, OldPath string }
	Patch      *struct{ Format, Text string }
	TerminalID string `json:"terminal_id"`
	Name       string `json:"name"`
	MimeType   string `json:"mimeType"`
}

// diffLine is a line of a diff: its sign, - or +, and its text.
type diffLine struct {
	sign byte
	text string
}

// diffOf returns the lines that a diff removes and adds, with the lines that
// stay left out. A text too large to compare is taken as replaced whole.
func diffOf(old, updated string) []diffLine {
	split := func(text string) []string {
		if text == "" {
			return nil
		}
		return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	}
	a, b := split(old), split(updated)
	var out []diffLine
	if len(a)*len(b) > 1<<22 {
		for _, line := range a {
			out = append(out, diffLine{'-', line})
		}
		for _, line := range b {
			out = append(out, diffLine{'+', line})
		}
		return out
	}
	// same[i][j] is the length of the longest run of lines that a[i:] and
	// b[j:] share in order.
	same := make([][]int, len(a)+1)
	for i := range same {
		same[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				same[i][j] = same[i+1][j+1] + 1
			} else {
				same[i][j] = max(same[i+1][j], same[i][j+1])
			}
		}
	}
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			i, j = i+1, j+1
		case i < len(a) && (j == len(b) || same[i+1][j] >= same[i][j+1]):
			out = append(out, diffLine{'-', a[i]})
			i++
		default:
			out = append(out, diffLine{'+', b[j]})
			j++
		}
	}
	return out
}

// changes returns a line for each diff of the content, such as
// "main.go  +12 −3".
func changes(entries []content) []string {
	var out []string
	for _, entry := range entries {
		if entry.Type != "diff" {
			continue
		}
		if len(entry.Changes) > 0 {
			for _, file := range entry.Changes {
				line := file.Operation + " " + file.Path
				if file.OldPath != "" {
					line += " from " + file.OldPath
				}
				out = append(out, ansi.Strip(line))
			}
			continue
		}
		added, removed := 0, 0
		for _, line := range diffOf(entry.OldText, entry.NewText) {
			if line.sign == '+' {
				added++
			} else {
				removed++
			}
		}
		out = append(out, fmt.Sprintf("%s  +%d −%d", entry.Path, added, removed))
	}
	return out
}

// diffPreview returns a diff as lines with the removed in red and the added
// in green, cut to limit lines and to width cells, after the heading lines
// if heading is set.
func diffPreview(entry content, heading bool, limit, width int) []string {
	var lines []string
	if len(entry.Changes) > 0 {
		for _, label := range changes([]content{entry}) {
			lines = append(lines, mutedStyle.Render(cut(label, width)))
		}
		if entry.Patch != nil && entry.Patch.Format == "git_patch" {
			for line := range strings.Lines(entry.Patch.Text) {
				if limit == 0 {
					lines = append(lines, mutedStyle.Render("…"))
					break
				}
				lines = append(lines, cut(ansi.Strip(strings.TrimSuffix(line, "\n")), width))
				limit--
			}
		}
		return lines
	}
	if heading {
		lines = append(lines, mutedStyle.Render(cut("--- "+entry.Path, width)), mutedStyle.Render(cut("+++ "+entry.Path, width)))
	}
	rows := diffOf(entry.OldText, entry.NewText)
	for _, row := range rows[:min(len(rows), limit)] {
		text := cut(string(row.sign)+" "+strings.ReplaceAll(row.text, "\t", "  "), width)
		if row.sign == '-' {
			lines = append(lines, errorStyle.Render(text))
		} else {
			lines = append(lines, goodStyle.Render(text))
		}
	}
	if more := len(rows) - limit; more > 0 {
		lines = append(lines, mutedStyle.Render(fmt.Sprintf("… %d more lines", more)))
	}
	return lines
}

// blockLines returns a line for each block of what the agent says or thinks
// that is not text, such as a picture: its name or its type.
func blockLines(entries []content, width int) []string {
	lines := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name
		if name == "" {
			name = entry.MimeType
		}
		if name == "" {
			name = entry.Type
		}
		lines = append(lines, "  "+mutedStyle.Render(cut("["+name+"]", width-2)))
	}
	return lines
}

// contentLines returns the lines of a tool call's content for the full view.
// A text that is the call's output is left to the output.
func contentLines(entries []content, output string, width int) []string {
	var lines []string
	for _, entry := range entries {
		switch entry.Type {
		case "text":
			if strings.TrimSpace(entry.Text) != output {
				lines = append(lines, detail("txt", entry.Text, width)...)
			}
		case "diff":
			for _, line := range diffPreview(entry, true, fullLines*2, width-4) {
				lines = append(lines, "    "+line)
			}
		case "terminal":
			lines = append(lines, "    "+mutedStyle.Render(cut("terminal "+entry.TerminalID, width-4)))
		}
	}
	return lines
}

// inputText returns a tool call's input for the full view: the command if it
// has one, else its compact JSON.
func inputText(input json.RawMessage) string {
	if command := commandOf(input); command != "" {
		return command
	}
	var out bytes.Buffer
	if json.Compact(&out, input) != nil {
		return prettyInput(input)
	}
	if out.String() == "null" {
		return ""
	}
	return out.String()
}

// commandOf returns the command that a tool call's input has, or is empty.
func commandOf(input json.RawMessage) string {
	var fields map[string]any
	if json.Unmarshal(input, &fields) != nil {
		return ""
	}
	for _, name := range []string{"command", "cmd"} {
		switch command := fields[name].(type) {
		case string:
			return command
		case []any:
			var words []string
			for _, word := range command {
				words = append(words, fmt.Sprint(word))
			}
			return strings.Join(words, " ")
		}
	}
	return ""
}

// summaryOf says what a tool call's input is about, in one line: its
// command, else its path, else its compact JSON.
func summaryOf(input json.RawMessage) string {
	if command := commandOf(input); command != "" {
		return oneLine(command)
	}
	var fields map[string]any
	if json.Unmarshal(input, &fields) == nil {
		for _, name := range []string{"path", "file_path", "filePath"} {
			if path, ok := fields[name].(string); ok && path != "" {
				return path
			}
		}
	}
	return oneLine(inputText(input))
}

// prettyInput returns a tool call's input as indented JSON, or its text.
func prettyInput(input json.RawMessage) string {
	if len(input) == 0 || string(input) == "null" {
		return ""
	}
	var out bytes.Buffer
	if json.Indent(&out, input, "", "  ") != nil {
		return strings.TrimSpace(string(input))
	}
	return out.String()
}

// detail returns the lines of a tool call's input or output under a label,
// cut to fullLines lines and to width cells.
func detail(label, text string, width int) []string {
	text = strings.TrimRight(text, " \n\t")
	if text == "" {
		return nil
	}
	rows := strings.Split(text, "\n")
	more := len(rows) - fullLines
	var lines []string
	for i, row := range rows[:min(len(rows), fullLines)] {
		head := strings.Repeat(" ", len(label)+2)
		if i == 0 {
			head = label + "  "
		}
		lines = append(lines, "    "+mutedStyle.Render(head+cut(strings.ReplaceAll(row, "\t", "  "), width-len(label)-8)))
	}
	if more > 0 {
		lines = append(lines, "    "+mutedStyle.Render(strings.Repeat(" ", len(label)+2)+fmt.Sprintf("… %d more lines", more)))
	}
	return lines
}

// took says when a turn ended, how long it took and how many tokens it used,
// such as "19:25 · 5s · 18 tokens", as far as it is known.
func (b turnBlock) took() string {
	var parts []string
	if !b.ended.IsZero() {
		parts = append(parts, clock(b.ended))
		begun := b.started
		if begun.IsZero() {
			begun = b.created
		}
		if !begun.IsZero() && !b.ended.Before(begun) {
			parts = append(parts, b.ended.Sub(begun).Round(time.Second).String())
		}
	}
	if b.used > 0 {
		parts = append(parts, tokens(uint64(b.used))+" tokens")
	}
	return strings.Join(parts, " · ")
}

// tookAfter is took after a separator, or empty if nothing is known.
func (b turnBlock) tookAfter() string {
	if took := b.took(); took != "" {
		return " · " + took
	}
	return ""
}

// clock returns the time of day, with the date if it is not today.
func clock(t time.Time) string {
	t = t.Local()
	if y, m, d := t.Date(); func() bool { ny, nm, nd := time.Now().Date(); return y == ny && m == nm && d == nd }() {
		return t.Format("15:04")
	}
	return t.Format("2006-01-02 15:04")
}

// toolMark marks a tool call by its status: a call that has not ended with
// a turn that has is marked as interrupted.
func toolMark(status string, interrupted bool) string {
	switch {
	case status == "completed":
		return goodStyle.Render("●")
	case status == "failed":
		return errorStyle.Render("●")
	case interrupted:
		return mutedStyle.Render("●")
	}
	return warnStyle.Render("●")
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

// renderBlocks renders the turns, oldest first, as the view says. It renders
// again only the turns that changed.
func renderBlocks(blocks []*turnBlock, v view) string {
	rendered := make([]string, len(blocks))
	for i, b := range blocks {
		if b.changed || b.shownView != v {
			b.shown, b.shownView, b.changed = b.render(v), v, false
		}
		rendered[i] = b.shown
	}
	return strings.Join(rendered, "\n\n")
}

// senderName returns the name of who the sender is, or else their subject.
func senderName(sender v1.Sender) string {
	return cmpOr(sender.Name, sender.Subject)
}
