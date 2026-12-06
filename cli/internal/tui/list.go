package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// list is a list of rows with a cursor, which scrolls to keep the cursor
// shown. Its rows are lines of text, or the cells of a table that the list
// fits to its width when it shows them.
type list struct {
	rows   []string
	cursor int
	// offset is the first row shown.
	offset int
	// heads, cells and flex are those of a table: the heads of its columns,
	// the cells of each row, and the column that takes what the others leave.
	heads []string
	cells [][]string
	flex  int
}

// set replaces the rows, and keeps the cursor on a row.
func (l *list) set(rows []string) {
	l.rows, l.heads, l.cells = rows, nil, nil
	l.cursor = min(l.cursor, max(len(rows)-1, 0))
}

// setTable replaces the rows with a table of the cells, under the heads, in
// which the column flex takes what the others leave.
func (l *list) setTable(heads []string, cells [][]string, flex int) {
	l.set(make([]string, len(cells)))
	l.heads, l.cells, l.flex = heads, cells, flex
}

// move moves the cursor by rows, within the list.
func (l *list) move(by int) {
	l.cursor = min(max(l.cursor+by, 0), max(len(l.rows)-1, 0))
}

// key moves the cursor as the key says, and reports whether the key was one
// of the list's.
func (l *list) key(msg tea.KeyPressMsg) bool {
	if msg.String() == "G" {
		l.move(len(l.rows))
		return true
	}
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
	case "end":
		l.move(len(l.rows))
	default:
		return false
	}
	return true
}

// gap is the space between the columns of a table.
const gap = 2

// minColumn is the least that a column of a table is cut to.
const minColumn = 8

// table lays out the cells in width cells: each column as wide as its widest
// cell, or head, if the columns fit. If not, the column flex gives up cells
// first, and then the widest of the others. It returns the line of heads and
// the lines of the rows.
func table(width, flex int, heads []string, cells [][]string) (string, []string) {
	columns := len(heads)
	widths := make([]int, columns)
	for i, head := range heads {
		widths[i] = ansi.StringWidth(head)
	}
	for _, row := range cells {
		for i, cell := range row[:min(len(row), columns)] {
			widths[i] = max(widths[i], ansi.StringWidth(cell))
		}
	}
	over := func() int {
		total := gap * (columns - 1)
		for _, w := range widths {
			total += w
		}
		return total - width
	}
	if excess := min(over(), max(widths[flex]-minColumn, 0)); excess > 0 {
		widths[flex] -= excess
	}
	for over() > 0 {
		widest := 0
		for i, w := range widths {
			if w > widths[widest] {
				widest = i
			}
		}
		if widths[widest] <= 1 {
			break
		}
		widths[widest] -= min(over(), max(widths[widest]-minColumn, 1))
	}
	line := func(row []string) string {
		var parts []string
		for i := range columns {
			cell := ""
			if i < len(row) {
				cell = row[i]
			}
			cell = cut(cell, widths[i])
			if i < columns-1 {
				cell += strings.Repeat(" ", max(widths[i]-ansi.StringWidth(cell), 0)+gap)
			}
			parts = append(parts, cell)
		}
		return strings.Join(parts, "")
	}
	rows := make([]string, len(cells))
	for i, row := range cells {
		rows[i] = line(row)
	}
	return mutedStyle.Render(line(heads)), rows
}

// view renders up to height lines in width cells, the cursor's row marked:
// the line of heads of a table, and, if the rows do not all fit, below them
// the range that is shown.
func (l *list) view(width, height int) string {
	if height <= 0 || len(l.rows) == 0 {
		return ""
	}
	rows := l.rows
	var lines []string
	if l.cells != nil {
		var head string
		head, rows = table(width-3, l.flex, l.heads, l.cells)
		lines = append(lines, "   "+head)
		height--
	}
	footer := len(rows) > height
	if footer {
		height--
	}
	height = max(height, 1)
	if l.cursor < l.offset {
		l.offset = l.cursor
	}
	if l.cursor >= l.offset+height {
		l.offset = l.cursor - height + 1
	}
	end := min(l.offset+height, len(rows))
	for i := l.offset; i < end; i++ {
		row := cut(rows[i], width-3)
		if i == l.cursor {
			lines = append(lines, selectedStyle.Render(" ▸ ")+selectedStyle.Render(row))
		} else {
			lines = append(lines, "   "+row)
		}
	}
	if footer {
		lines = append(lines, "   "+mutedStyle.Render(fmt.Sprintf("%d–%d / %d", l.offset+1, end, len(rows))))
	}
	return strings.Join(lines, "\n")
}
