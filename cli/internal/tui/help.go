package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

// helpSection is a part of a help screen: a name, and the keys that it
// covers.
type helpSection struct {
	name string
	keys []hint
}

// helpScreen lists the keys of the screen below it, and those of the forms
// and the conversation, including those that the line of hints leaves out.
type helpScreen struct {
	sections []helpSection
}

func newHelp(sections []helpSection) *helpScreen {
	return &helpScreen{sections: sections}
}

func (h *helpScreen) title() string { return "Keys" }

func (h *helpScreen) init() tea.Cmd { return nil }

func (h *helpScreen) update(tea.Msg) tea.Cmd { return nil }

func (h *helpScreen) hints() []hint { return nil }

func (h *helpScreen) view(width, height int) string {
	var lines []string
	for i, section := range h.sections {
		if i > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, " "+headingStyle.Render(section.name))
		for _, k := range section.keys {
			lines = append(lines, "   "+keyStyle.Render(pad(k.key, 20))+mutedStyle.Render(k.does))
		}
	}
	return strings.Join(lines, "\n")
}

// listHelp are the keys that move the cursor of a list.
func listHelp() helpSection {
	return helpSection{"Moving in a list", []hint{
		{"↑ ↓ or k j", "move the cursor"}, {"pgup pgdn", "move ten rows"}, {"home g", "first row"}, {"end G", "last row"},
	}}
}

// formHelp are the keys of a form, some of which its line of hints leaves
// out.
func formHelp() helpSection {
	return helpSection{"In a form", []hint{
		{"enter or tab", "next field, and send after the last"}, {"shift+tab", "back a field"},
		{"ctrl+j shift+enter", "new line in a field of many lines"}, {"ctrl+e", "edit a field of many lines in $EDITOR"},
		{"space or x", "pick in a choice of many"}, {"/", "filter the options of a choice"},
		{"esc", "cancel, after asking if you changed something"},
	}}
}

// chatHelp are the keys of a conversation.
func chatHelp() helpSection {
	return helpSection{"In a conversation", []hint{
		{"enter", "send the message"}, {"ctrl+j shift+enter", "new line in the message"},
		{"@", "mention a file to send it with the message: tab opens a folder"},
		{"ctrl+r", "read more items and full fields"}, {"pgup pgdn", "scroll the conversation"}, {"ctrl+x", "cancel your running turn, or else your newest queued message"},
		{"1 2 3 …", "answer an approval request by the option's number"}, {"↑ ↓ enter", "or choose an option and answer"},
		{"/mcp", "change the MCP servers of the session's next turns"}, {"/shell", "open a shell in the session's sandbox"},
		{"/fork", "fork the session into a new one that goes on from its last turn, and open it"},
		{"/help", "show these keys"},
		{"esc", "back: the turn goes on"},
	}}
}

// helpOf returns the help of a screen with the keys of its own, and the keys
// that every screen takes.
func helpOf(name string, keys []hint, withList bool) []helpSection {
	sections := []helpSection{{name, keys}}
	if withList {
		sections = append(sections, listHelp())
	}
	return append(sections, formHelp(), chatHelp(), helpSection{"Everywhere", []hint{
		{"?", "this help"}, {"esc", "back to the screen before"}, {"q", "quit"}, {"ctrl+c", "quit, also in a form"},
	}})
}
