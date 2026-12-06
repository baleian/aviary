package tui

import (
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// The palette, chosen to read on dark and light terminals alike.
var (
	sky    = lipgloss.Color("#38bdf8")
	violet = lipgloss.Color("#a78bfa")
	grey   = lipgloss.Color("#8b949e")
	green  = lipgloss.Color("#3fb950")
	amber  = lipgloss.Color("#d29922")
	red    = lipgloss.Color("#f85149")
)

var (
	titleStyle    = lipgloss.NewStyle().Bold(true).Foreground(sky)
	headingStyle  = lipgloss.NewStyle().Bold(true)
	mutedStyle    = lipgloss.NewStyle().Foreground(grey)
	selectedStyle = lipgloss.NewStyle().Bold(true).Foreground(sky)
	keyStyle      = lipgloss.NewStyle().Bold(true).Foreground(violet)
	errorStyle    = lipgloss.NewStyle().Foreground(red)
	goodStyle     = lipgloss.NewStyle().Foreground(green)
	warnStyle     = lipgloss.NewStyle().Foreground(amber)
	boxStyle      = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(grey).Padding(0, 1)
)

// logo is Aviary's name in block letters.
var logo = []string{
	" █████╗ ██╗   ██╗██╗ █████╗ ██████╗ ██╗   ██╗",
	"██╔══██╗██║   ██║██║██╔══██╗██╔══██╗╚██╗ ██╔╝",
	"███████║██║   ██║██║███████║██████╔╝ ╚████╔╝ ",
	"██╔══██║╚██╗ ██╔╝██║██╔══██║██╔══██╗  ╚██╔╝  ",
	"██║  ██║ ╚████╔╝ ██║██║  ██║██║  ██║   ██║   ",
	"╚═╝  ╚═╝  ╚═══╝  ╚═╝╚═╝  ╚═╝╚═╝  ╚═╝   ╚═╝   ",
}

// shades color the logo's rows, from sky to violet.
var shades = []color.Color{
	lipgloss.Color("#7dd3fc"), lipgloss.Color("#60a5fa"), lipgloss.Color("#818cf8"),
	lipgloss.Color("#a78bfa"), lipgloss.Color("#c084fc"), lipgloss.Color("#a78bfa"),
}

// logoView returns the logo, or the name on one line where the logo does not
// fit the width.
func logoView(width int) string {
	if width < ansi.StringWidth(logo[0])+2 {
		return brand()
	}
	lines := make([]string, len(logo))
	for i, line := range logo {
		lines[i] = " " + lipgloss.NewStyle().Foreground(shades[i]).Render(line)
	}
	return strings.Join(lines, "\n") + "\n " + mutedStyle.Render("agents in sandboxes, over A2A")
}

// brand returns Aviary's name on one line.
func brand() string {
	return titleStyle.Render("◆ Aviary")
}

// cut cuts the text to width cells, with an ellipsis if it is longer.
func cut(text string, width int) string {
	if width <= 0 {
		return ""
	}
	return ansi.Truncate(text, width, "…")
}

// pad pads the text with spaces to width cells, as a column of a table: the
// text is cut so that at least a space follows it.
func pad(text string, width int) string {
	text = cut(text, width-1)
	return text + strings.Repeat(" ", max(width-ansi.StringWidth(text), 0))
}

// oneLine returns the text's first line, with an ellipsis if more follows.
func oneLine(text string) string {
	line, rest, more := strings.Cut(strings.TrimSpace(text), "\n")
	if more && strings.TrimSpace(rest) != "" {
		return line + " …"
	}
	return line
}

// fit cuts each of the lines to width cells and keeps the first height of
// them, padding with empty lines to height.
func fit(text string, width, height int) string {
	lines := strings.Split(text, "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	for i, line := range lines {
		lines[i] = cut(line, width)
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	return strings.Join(lines, "\n")
}

// orDash returns the text, or a dash if it is empty.
func orDash(text string) string {
	if text == "" {
		return "-"
	}
	return text
}

// errorView returns why a request failed as lines of a body, wrapped to
// width cells.
func errorView(err error, width int) string {
	lines := strings.Split(ansi.Wrap(explain(err), max(width-2, 10), ""), "\n")
	for i, line := range lines {
		lines[i] = " " + errorStyle.Render(line)
	}
	return strings.Join(lines, "\n")
}
