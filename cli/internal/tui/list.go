package tui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
)

// list is a list of rows with a cursor, which scrolls to keep the cursor
// shown.
type list struct {
	rows   []string
	cursor int
	// offset is the first row shown.
	offset int
}

// set replaces the rows, and keeps the cursor on a row.
func (l *list) set(rows []string) {
	l.rows = rows
	l.cursor = min(l.cursor, max(len(rows)-1, 0))
}

// move moves the cursor by rows, within the list.
func (l *list) move(by int) {
	l.cursor = min(max(l.cursor+by, 0), max(len(l.rows)-1, 0))
}

// key moves the cursor as the key says, and reports whether the key was one
// of the list's.
func (l *list) key(msg tea.KeyPressMsg) bool {
	switch shortcut(msg) {
	case "up", "k":
		l.move(-1)
	case "down", "j":
		l.move(1)
	case "pgup":
		l.move(-10)
	case "pgdown":
		l.move(10)
	case "home", "g":
		l.cursor = 0
	case "end", "G":
		l.move(len(l.rows))
	default:
		return false
	}
	return true
}

// view renders up to height rows in width cells, the cursor's row marked.
func (l *list) view(width, height int) string {
	if height <= 0 || len(l.rows) == 0 {
		return ""
	}
	if l.cursor < l.offset {
		l.offset = l.cursor
	}
	if l.cursor >= l.offset+height {
		l.offset = l.cursor - height + 1
	}
	var lines []string
	for i := l.offset; i < len(l.rows) && i < l.offset+height; i++ {
		row := cut(l.rows[i], width-3)
		if i == l.cursor {
			lines = append(lines, selectedStyle.Render(" ▸ ")+selectedStyle.Render(row))
		} else {
			lines = append(lines, "   "+row)
		}
	}
	return strings.Join(lines, "\n")
}
