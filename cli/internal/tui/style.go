package tui

import (
	"image/color"
	"strings"

	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// The palette, which applyPalette sets for a dark or a light terminal.
var (
	sky, violet, grey, green, amber, red color.Color
	// dark reports whether the palette is the one for a dark terminal.
	dark bool
)

// The styles of the screens, which applyPalette builds from the palette.
var (
	titleStyle, headingStyle, mutedStyle, selectedStyle, keyStyle lipgloss.Style
	errorStyle, goodStyle, warnStyle, boxStyle                    lipgloss.Style
)

func init() { applyPalette(true) }

// applyPalette sets the palette and the styles for a dark or a light
// terminal. Screens read the styles as they render, so they pick it up at
// once.
func applyPalette(isDark bool) {
	dark = isDark
	pick := lipgloss.LightDark(isDark)
	c := lipgloss.Color
	sky, violet, grey = pick(c("#0369a1"), c("#38bdf8")), pick(c("#8250df"), c("#a78bfa")), pick(c("#57606a"), c("#8b949e"))
	green, amber, red = pick(c("#1a7f37"), c("#3fb950")), pick(c("#9a6700"), c("#d29922")), pick(c("#cf222e"), c("#f85149"))
	titleStyle = lipgloss.NewStyle().Bold(true).Foreground(sky)
	headingStyle = lipgloss.NewStyle().Bold(true)
	mutedStyle = lipgloss.NewStyle().Foreground(grey)
	selectedStyle = lipgloss.NewStyle().Bold(true).Foreground(sky)
	keyStyle = lipgloss.NewStyle().Bold(true).Foreground(violet)
	errorStyle = lipgloss.NewStyle().Foreground(red)
	goodStyle = lipgloss.NewStyle().Foreground(green)
	warnStyle = lipgloss.NewStyle().Foreground(amber)
	boxStyle = lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(grey).Padding(0, 1)
	shades = []color.Color{
		pick(c("#0369a1"), c("#7dd3fc")), pick(c("#1d4ed8"), c("#60a5fa")), pick(c("#4f46e5"), c("#818cf8")),
		pick(c("#8250df"), c("#a78bfa")), pick(c("#9333ea"), c("#c084fc")), pick(c("#8250df"), c("#a78bfa")),
	}
	marked.renderer = nil
}

// theme is the theme of the forms, from the palette.
func theme(bool) *huh.Styles {
	t := huh.ThemeBase(dark)
	t.Focused.Base = t.Focused.Base.BorderForeground(sky)
	t.Focused.Card = t.Focused.Base
	t.Focused.Title = t.Focused.Title.Foreground(sky).Bold(true)
	t.Focused.NoteTitle = t.Focused.NoteTitle.Foreground(sky).Bold(true).MarginBottom(1)
	t.Focused.Description = t.Focused.Description.Foreground(grey)
	t.Focused.ErrorIndicator = t.Focused.ErrorIndicator.Foreground(red)
	t.Focused.ErrorMessage = t.Focused.ErrorMessage.Foreground(red)
	t.Focused.SelectSelector = t.Focused.SelectSelector.Foreground(violet)
	t.Focused.NextIndicator = t.Focused.NextIndicator.Foreground(violet)
	t.Focused.PrevIndicator = t.Focused.PrevIndicator.Foreground(violet)
	t.Focused.Option = t.Focused.Option.Foreground(sky).Bold(true)
	t.Focused.MultiSelectSelector = t.Focused.MultiSelectSelector.Foreground(violet)
	t.Focused.SelectedOption = t.Focused.SelectedOption.Foreground(sky).Bold(true)
	t.Focused.SelectedPrefix = lipgloss.NewStyle().Foreground(green).SetString("✓ ")
	t.Focused.UnselectedPrefix = lipgloss.NewStyle().Foreground(grey).SetString("• ")
	t.Focused.TextInput.Cursor = t.Focused.TextInput.Cursor.Foreground(sky)
	t.Focused.TextInput.Placeholder = t.Focused.TextInput.Placeholder.Foreground(grey)
	t.Focused.TextInput.Prompt = t.Focused.TextInput.Prompt.Foreground(violet)
	t.Blurred = t.Focused
	t.Blurred.Base = t.Focused.Base.BorderStyle(lipgloss.HiddenBorder())
	t.Blurred.Card = t.Blurred.Base
	t.Blurred.Option = lipgloss.NewStyle()
	t.Blurred.Title = lipgloss.NewStyle().Foreground(grey)
	t.Blurred.NextIndicator = lipgloss.NewStyle()
	t.Blurred.PrevIndicator = lipgloss.NewStyle()
	t.Group.Title = t.Focused.Title
	t.Group.Description = t.Focused.Description
	return t
}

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
var shades []color.Color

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
