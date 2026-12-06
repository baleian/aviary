package tui

import (
	"strings"

	"charm.land/glamour/v2"
	glamouransi "charm.land/glamour/v2/ansi"
	"charm.land/glamour/v2/styles"
	"github.com/charmbracelet/x/ansi"
)

// marked is the renderer of Markdown for the width that the conversation has.
var marked struct {
	width    int
	renderer *glamour.TermRenderer
}

// markdownStyle is Glamour's style for the terminal's background without what a conversation brings
// itself: margins, a color for the text that would be wrong on a light
// terminal, backgrounds and highlighting of code.
func markdownStyle() glamouransi.StyleConfig {
	style := styles.DarkStyleConfig
	if !dark {
		style = styles.LightStyleConfig
	}
	none := uint(0)
	style.Document.BlockPrefix, style.Document.BlockSuffix, style.Document.Color, style.Document.Margin = "", "", nil, &none
	style.H1.Prefix, style.H1.Suffix, style.H1.Color, style.H1.BackgroundColor = "# ", "", nil, nil
	style.Code.BackgroundColor = nil
	style.CodeBlock.Margin, style.CodeBlock.Chroma = &none, nil
	return style
}

// markdown renders the text as Markdown in width cells, or wraps it as plain
// text if it cannot be rendered.
func markdown(text string, width int) string {
	if marked.renderer == nil || marked.width != width {
		renderer, err := glamour.NewTermRenderer(glamour.WithStyles(markdownStyle()), glamour.WithWordWrap(width))
		if err != nil {
			return wrapped(text, width)
		}
		marked.width, marked.renderer = width, renderer
	}
	out, err := marked.renderer.Render(text)
	if err != nil {
		return wrapped(text, width)
	}
	lines := strings.Split(strings.ReplaceAll(strings.Trim(out, "\n"), "\t", "    "), "\n")
	for i, line := range lines {
		lines[i] = strings.TrimRight(line, " ")
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n")
}

// wrapped wraps the text in width cells.
func wrapped(text string, width int) string {
	return ansi.Wrap(text, width, "")
}
