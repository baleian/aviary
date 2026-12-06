package tui

import (
	"errors"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	v1 "aviary/api/v1"
)

// headerList is the list of the headers of a model provider or an MCP
// server, which its form shows after its other fields. A header is added or
// changed one at a time, in a form of its own: its name, how its value is
// kept, and its value.
type headerList struct {
	headers []v1.Header
	cursor  int
	// store reports whether the space has a secret store, whose keys a value
	// may name.
	store bool
	// form is the form of a header while it is open, and at the header that
	// it changes, or -1 for a new one.
	form   *huh.Form
	at     int
	answer headerAnswers
}

// headerAnswers are the answers of a header's form.
type headerAnswers struct {
	name, kept, value string
}

// headerStep is where the person goes from the list.
type headerStep int

const (
	headersStay headerStep = iota
	headersDone
	headersBack
)

func newHeaderList(headers []v1.Header, store bool) *headerList {
	return &headerList{headers: slices.Clone(headers), store: store, at: -1}
}

// update takes a message while the list is on the screen, and says whether
// the person goes on from the list or back to the form.
func (l *headerList) update(msg tea.Msg) (tea.Cmd, headerStep) {
	if l.form != nil {
		if key, ok := msg.(tea.KeyPressMsg); ok && key.String() == "esc" {
			l.form = nil
			return nil, headersStay
		}
		model, cmd := l.form.Update(msg)
		if form, ok := model.(*huh.Form); ok {
			l.form = form
		}
		switch l.form.State {
		case huh.StateCompleted:
			l.put()
			l.form = nil
		case huh.StateAborted:
			l.form = nil
		}
		return cmd, headersStay
	}
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return nil, headersStay
	}
	switch shortcut(key) {
	case "up", "k":
		l.cursor = max(l.cursor-1, 0)
	case "down", "j":
		l.cursor = min(l.cursor+1, max(len(l.headers)-1, 0))
	case "a":
		return l.open(-1), headersStay
	case "e":
		if len(l.headers) > 0 {
			return l.open(l.cursor), headersStay
		}
	case "d":
		if len(l.headers) > 0 {
			l.headers = slices.Delete(l.headers, l.cursor, l.cursor+1)
			l.cursor = min(l.cursor, max(len(l.headers)-1, 0))
		}
	case "enter":
		return nil, headersDone
	case "esc":
		return nil, headersBack
	}
	return nil, headersStay
}

// open opens the form of the header at, or of a new header if at is -1.
func (l *headerList) open(at int) tea.Cmd {
	l.at, l.answer = at, headerAnswers{kept: keptPlain}
	stored := false
	if at >= 0 {
		header := l.headers[at]
		l.answer.name = header.Name
		switch {
		case header.Secret == nil:
			l.answer.value = header.Value
		case header.Secret.Stored:
			l.answer.kept, stored = keptStored, true
		case header.Secret.Key != "":
			l.answer.kept, l.answer.value = keptStore, header.Secret.Key
		default:
			l.answer.kept, l.answer.value = keptSecret, header.Secret.Value
		}
	}
	kinds := []huh.Option[string]{huh.NewOption("In plain text", keptPlain), huh.NewOption("As a secret", keptSecret)}
	if l.store {
		kinds = append(kinds, huh.NewOption("A key of the space's secret store", keptStore))
	}
	if stored {
		kinds = append(kinds, huh.NewOption("The stored value, as it is", keptStored))
	}
	a := &l.answer
	l.form = huh.NewForm(
		huh.NewGroup(
			huh.NewInput().Title("Name").Value(&a.name).Validate(headerName),
			huh.NewSelect[string]().Title("Its value").Description("A value in plain text is shown; a secret is not shown again.").
				Options(kinds...).Value(&a.kept),
		),
		huh.NewGroup(
			huh.NewInput().Title("Value").Value(&a.value).Validate(required("a value")),
		).WithHideFunc(func() bool { return a.kept != keptPlain }),
		huh.NewGroup(
			huh.NewInput().Title("Value").EchoMode(huh.EchoModePassword).Value(&a.value).Validate(required("a value")),
		).WithHideFunc(func() bool { return a.kept != keptSecret }),
		huh.NewGroup(
			huh.NewInput().Title("Key of the secret store").Value(&a.value).Validate(required("a key")),
		).WithHideFunc(func() bool { return a.kept != keptStore }),
	).WithTheme(huh.ThemeFunc(huh.ThemeCharm)).WithShowHelp(false)
	return l.form.Init()
}

// put puts the header that the form gives into the list: in place of the
// one that the form changes, and of another of the same name.
func (l *headerList) put() {
	a := l.answer
	header := v1.Header{Name: strings.ToLower(strings.TrimSpace(a.name))}
	value := strings.TrimSpace(a.value)
	switch a.kept {
	case keptSecret:
		header.Secret = &v1.Secret{Value: value}
	case keptStore:
		header.Secret = &v1.Secret{Key: value}
	case keptStored:
		header.Secret = &v1.Secret{Stored: true}
	default:
		header.Value = value
	}
	at := l.at
	if same := slices.IndexFunc(l.headers, func(other v1.Header) bool { return other.Name == header.Name }); same >= 0 && same != at {
		if at >= 0 {
			l.headers = slices.Delete(l.headers, at, at+1)
			if same > at {
				same--
			}
		}
		at = same
	}
	if at < 0 {
		l.headers = append(l.headers, header)
		l.cursor = len(l.headers) - 1
		return
	}
	l.headers[at] = header
	l.cursor = at
}

func (l *headerList) view(width int) string {
	if l.form != nil {
		title := "New header"
		if l.at >= 0 {
			title = "Change the header " + l.headers[l.at].Name
		}
		lines := strings.Split(l.form.WithWidth(min(width-2, 100)).View(), "\n")
		for i, line := range lines {
			lines[i] = " " + line
		}
		return " " + headingStyle.Render(title) + "\n\n" + strings.Join(lines, "\n")
	}
	lines := []string{" " + headingStyle.Render("Headers") + mutedStyle.Render("  every request to the endpoint carries them"), ""}
	if len(l.headers) == 0 {
		lines = append(lines, "   "+mutedStyle.Render("None."))
	}
	for i, header := range l.headers {
		mark := "  "
		if i == l.cursor {
			mark = selectedStyle.Render("▸ ")
		}
		kept, value := headerShown(header)
		lines = append(lines, " "+mark+pad(header.Name, 28)+pad(mutedStyle.Render(kept), 16)+value)
	}
	return strings.Join(lines, "\n")
}

func (l *headerList) hints() []hint {
	if l.form != nil {
		return []hint{{"enter", "next"}, {"shift+tab", "back a field"}, {"esc", "leave the header"}}
	}
	return []hint{{"a", "add a header"}, {"e", "change"}, {"d", "delete"}, {"enter", "go on"}, {"esc", "back to the form"}}
}

// headerShown says how a header's value is kept, and shows the value if it
// is shown.
func headerShown(header v1.Header) (string, string) {
	switch {
	case header.Secret == nil:
		return "plain text", header.Value
	case header.Secret.Key != "":
		return "secret store", header.Secret.Key
	case header.Secret.Stored:
		return "secret", mutedStyle.Render("stored")
	}
	return "secret", "••••"
}

// headerName checks a header's name.
func headerName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("give a name")
	}
	for _, r := range strings.ToLower(name) {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("-._~", r)) {
			return errors.New("a header's name has letters, digits, -, ., _ and ~")
		}
	}
	return nil
}
