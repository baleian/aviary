package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	v1 "aviary/api/v1"
	"aviary/cli/internal/client"
)

// env is what the screens share: the API, and who calls it.
type env struct {
	ctx    context.Context
	api    *client.Client
	config Config
	me     v1.Me
	// width is the terminal's, in cells.
	width int
	// shiftEnter reports that the terminal tells shift+enter from enter.
	shiftEnter bool
	// a2a is the address below which the agents' cards say that clients
	// call them, once a2aKnown, or empty if no one else reaches it.
	a2a      string
	a2aKnown bool
	// dir is the folder that the paths that a message mentions are relative
	// to: where aviary runs.
	dir string
}

// failureLines is how many lines a failure takes on the status line.
const failureLines = 3

// noticeFor is how long a notice stays on the status line.
const noticeFor = 4 * time.Second

// newLine names the key that begins a new line in a field of many lines, as
// the hints tell it: shift+enter, where the terminal tells it from enter, or
// else ctrl+j, which does it in every terminal.
func newLine(e *env) string {
	if e != nil && e.shiftEnter {
		return "shift+enter"
	}
	return "ctrl+j"
}

// shortcut returns the name of the key as the shortcuts take it: a letter in
// lower case, so that a shortcut works with caps lock or shift as well.
func shortcut(msg tea.KeyPressMsg) string {
	name := msg.String()
	if utf8.RuneCountInString(name) == 1 {
		return strings.ToLower(name)
	}
	return name
}

// helper is a screen that has a help screen, which the question mark opens.
type helper interface {
	help() []helpSection
}

// screen is a screen of the UI. The app keeps a stack of screens and shows
// the one on top: a screen opens another by pushing it, and Esc goes back to
// the one below.
type screen interface {
	// title names the screen in the path at the top.
	title() string
	// init returns the command that loads what the screen shows.
	init() tea.Cmd
	// update takes a message for the screen: a key, or what one of its
	// commands brought.
	update(msg tea.Msg) tea.Cmd
	// view renders the screen in width by height cells.
	view(width, height int) string
	// hints are the keys that the screen takes, for the bottom line.
	hints() []hint
}

// capturer is a screen that takes the keys that otherwise go back or quit,
// such as a screen with a form or an input.
type capturer interface {
	capturing() bool
}

// resumer is a screen that loads again when the screen above it closes, as
// after a form changed what it shows.
type resumer interface {
	resume() tea.Cmd
}

// fullScreen is a screen that wants all of the window, without the logo and
// the path.
type fullScreen interface {
	full() bool
}

// repainter is a screen that draws again in the palette when it changes.
type repainter interface {
	repaint()
}

// mouser is a screen that takes the mouse, as the conversation takes its
// wheel to scroll. While it shows, a terminal selects text with shift held.
type mouser interface {
	mouse() bool
}

// closer is a screen that ends what it runs when it closes, such as its
// streams.
type closer interface {
	close()
}

// follower is a screen that follows what changes in its space, as the screen
// of the space reads it from the space's events.
type follower interface {
	follow(change spaceChange) tea.Cmd
}

// logoRows is the fewest rows of a terminal in which the home screen shows
// the logo.
const logoRows = 30

// hint is a key that a screen takes, and what it does.
type hint struct{ key, does string }

// Messages between the screens and the app.
type (
	pushMsg   struct{ to screen }
	popMsg    struct{}
	statusMsg struct {
		text   string
		failed bool
		// asks is set for a question that waits for a key, which stays.
		asks bool
		// err is why a request failed, if the status tells it.
		err error
	}
	// accessLost is the end of the caller's access to a space.
	accessLost struct{ space string }
	// meKnown is who the API takes the caller for, as it asked again.
	meKnown struct{ me v1.Me }
	// statusExpired is the end of the time that the notice of the sequence
	// stays.
	statusExpired struct{ seq int }
	// toMsg is a message for a screen, which reaches it wherever it is in the
	// stack, and is dropped if it is gone.
	toMsg struct {
		to  screen
		msg tea.Msg
	}
	// spaceChange is what changed in the named space, for every screen that
	// follows it: an event of the space, or none where the screens may have
	// missed events, and read what they show again.
	spaceChange struct {
		space string
		event *client.SpaceEvent
	}
)

// push returns the command that opens the screen.
func push(s screen) tea.Cmd {
	return func() tea.Msg { return pushMsg{s} }
}

// back returns the command that closes the top screen.
func back() tea.Msg { return popMsg{} }

// told returns the command that shows the text on the status line.
func told(text string) tea.Cmd {
	return func() tea.Msg { return statusMsg{text: text} }
}

// asked returns the command that shows a question that the next key answers.
func asked(text string) tea.Cmd {
	return func() tea.Msg { return statusMsg{text: text, asks: true} }
}

// refused returns the command that shows why a request failed.
func refused(err error) tea.Cmd {
	return func() tea.Msg {
		if lostIt := lost(err); lostIt != nil {
			return lostIt()
		}
		return statusMsg{text: explain(err), failed: true, err: err}
	}
}

// spaceGone finds the space that the API refuses as not found where the
// caller has no role in it.
var spaceGone = regexp.MustCompile(`^no space named "([^"]*)"`)

// lost returns the command that tells that the caller lost access to a
// space, if the error is the API's refusal for a space that the caller may
// not use, or nil.
func lost(err error) tea.Cmd {
	var refusal *client.Error
	if !errors.As(err, &refusal) || refusal.Status != http.StatusNotFound || refusal.Code != "not_found" {
		return nil
	}
	found := spaceGone.FindStringSubmatch(refusal.Message)
	if found == nil {
		return nil
	}
	return func() tea.Msg { return accessLost{found[1]} }
}

// forbidden reports whether err is a refusal for what the caller may not
// do.
func forbidden(err error) bool {
	var refusal *client.Error
	if errors.As(err, &refusal) {
		return refusal.Status == http.StatusForbidden
	}
	if err == nil {
		return false
	}
	found := httpStatus.FindStringSubmatch(err.Error())
	return found != nil && found[1] == "403"
}

// explain returns why a request failed, for a person: the API's reason, and
// what to do about a missing sign-in. It reads the A2A client's errors as
// well, which carry the status of a refusal in their text.
func explain(err error) string {
	var refusal *client.Error
	if errors.As(err, &refusal) {
		return refusalText(refusal.Status, refusal.Error())
	}
	if found := httpStatus.FindStringSubmatch(err.Error()); found != nil {
		status, _ := strconv.Atoi(found[1])
		if status == http.StatusUnauthorized || status == http.StatusForbidden {
			return refusalText(status, reasonIn(found[2], status))
		}
	}
	return err.Error()
}

// httpStatus finds the status that the A2A client reports for a response
// that is not a success, and the body that follows it.
var httpStatus = regexp.MustCompile(`unexpected HTTP status (\d{3})(?:: (?s:(.*)))?`)

// reasonIn returns the reason that a response's body gives, or what the
// status is called.
func reasonIn(body string, status int) string {
	body = strings.TrimSpace(body)
	var parsed struct{ Message, Error string }
	if json.Unmarshal([]byte(body), &parsed) == nil {
		body = cmpOr(parsed.Message, parsed.Error)
	}
	return cmpOr(body, http.StatusText(status))
}

// cmpOr returns the first of the texts that is not empty.
func cmpOr(texts ...string) string {
	for _, text := range texts {
		if text != "" {
			return text
		}
	}
	return ""
}

// refusalText says why a request was refused, and what to do about a missing
// sign-in.
func refusalText(status int, reason string) string {
	switch status {
	case http.StatusUnauthorized:
		return "Sign-in required: " + reason + ". Run aviary login, or pass a token with --token-file or $AVIARY_TOKEN_FILE."
	case http.StatusForbidden:
		return "Refused: " + reason
	}
	return reason
}

// app is the UI: a stack of screens, with the status line.
type app struct {
	env    *env
	stack  []screen
	width  int
	height int
	status statusMsg
	// statusSeq counts the statuses, so that a notice's end takes down only
	// that notice.
	statusSeq int
}

func newApp(e *env, first ...screen) *app {
	return &app{env: e, stack: first, width: 80, height: 24}
}

func (a *app) top() screen {
	return a.stack[len(a.stack)-1]
}

func (a *app) Init() tea.Cmd {
	cmds := make([]tea.Cmd, len(a.stack))
	for i, s := range a.stack {
		cmds[i] = s.init()
	}
	return tea.Batch(append(cmds, tea.RequestBackgroundColor)...)
}

func (a *app) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyboardEnhancementsMsg:
		a.env.shiftEnter = msg.SupportsKeyDisambiguation()
		return a, nil
	case tea.BackgroundColorMsg:
		applyPalette(msg.IsDark())
		for _, s := range a.stack {
			if r, ok := s.(repainter); ok {
				r.repaint()
			}
		}
		return a, nil
	case tea.WindowSizeMsg:
		a.width, a.height = msg.Width, msg.Height
		a.env.width = msg.Width
		return a, a.top().update(a.bodySize())
	case tea.KeyPressMsg:
		if !a.status.failed {
			// A failure stays until another status replaces it.
			a.status = statusMsg{}
		}
		capturing := false
		if c, ok := a.top().(capturer); ok {
			capturing = c.capturing()
		}
		switch shortcut(msg) {
		case "ctrl+c":
			return a, tea.Quit
		case "q":
			if !capturing {
				return a, tea.Quit
			}
		case "esc":
			if !capturing {
				return a, a.close()
			}
		case "?":
			if h, ok := a.top().(helper); ok && !capturing {
				return a, push(newHelp(h.help()))
			}
		}
	case pushMsg:
		a.leaveStatus()
		a.stack = append(a.stack, msg.to)
		return a, tea.Batch(msg.to.init(), msg.to.update(a.bodySize()))
	case popMsg:
		return a, a.close()
	case accessLost:
		for len(a.stack) > 1 {
			a.close()
		}
		a.status = statusMsg{text: fmt.Sprintf("You no longer have access to %q.", msg.space), failed: true}
		a.statusSeq++
		if r, ok := a.top().(resumer); ok {
			return a, r.resume()
		}
		return a, nil
	case meKnown:
		a.env.me = msg.me
		return a, nil
	case statusMsg:
		a.status = msg
		a.statusSeq++
		if forbidden(msg.err) {
			// The caller's roles may have changed.
			e := a.env
			return a, func() tea.Msg {
				me, err := e.api.Me(e.ctx)
				if err != nil {
					return nil
				}
				return meKnown{me}
			}
		}
		if msg.text == "" || msg.failed || msg.asks {
			return a, nil
		}
		seq := a.statusSeq
		return a, tea.Tick(noticeFor, func(time.Time) tea.Msg { return statusExpired{seq} })
	case statusExpired:
		if msg.seq == a.statusSeq {
			a.status = statusMsg{}
		}
		return a, nil
	case toMsg:
		for _, s := range a.stack {
			if s == msg.to {
				return a, s.update(msg.msg)
			}
		}
		return a, nil
	case spaceChange:
		var cmds []tea.Cmd
		for _, s := range a.stack {
			if f, ok := s.(follower); ok {
				cmds = append(cmds, f.follow(msg))
			}
		}
		return a, tea.Batch(cmds...)
	}
	return a, a.top().update(msg)
}

// bodySize returns the size that a screen has below the path and above the
// keys, which a screen that sizes what it holds, such as a form, takes.
func (a *app) bodySize() tea.WindowSizeMsg {
	return tea.WindowSizeMsg{Width: a.width, Height: max(a.height-4, 5)}
}

// close closes the top screen, unless it is the only one, and returns what
// the screen below does when it shows again.
func (a *app) close() tea.Cmd {
	if len(a.stack) == 1 {
		return nil
	}
	if c, ok := a.top().(closer); ok {
		c.close()
	}
	a.stack = a.stack[:len(a.stack)-1]
	a.leaveStatus()
	if r, ok := a.top().(resumer); ok {
		return r.resume()
	}
	return nil
}

func (a *app) View() tea.View {
	top := a.top()
	var head []string
	if f, ok := top.(fullScreen); !ok || !f.full() {
		if _, ok := top.(*home); ok && a.height >= logoRows {
			head = append(head, logoView(a.width), "")
		}
		var path []string
		for _, s := range a.stack {
			path = append(path, s.title())
		}
		head = append(head, " "+brand()+mutedStyle.Render(" › ")+headingStyle.Render(strings.Join(path, " › ")), "")
	}
	foot := []string{" " + a.hintLine()}
	if a.status.text != "" {
		style := goodStyle
		if a.status.failed {
			style = errorStyle
		}
		lines := []string{cut(a.status.text, a.width-2)}
		if a.status.failed {
			// A failure that is long wraps, to a few lines.
			lines = strings.Split(ansi.Wrap(a.status.text, max(a.width-2, 10), ""), "\n")
			if len(lines) > failureLines {
				lines = append(lines[:failureLines-1], cut(lines[failureLines-1]+"…", a.width-2))
			}
		}
		for i, line := range lines {
			lines[i] = " " + style.Render(line)
		}
		foot = append(lines, foot...)
	}
	header := strings.Join(head, "\n")
	height := a.height - len(foot)
	if header != "" {
		height -= strings.Count(header, "\n") + 1
	}
	body := fit(top.view(a.width, max(height, 1)), a.width, max(height, 1))
	parts := []string{body, strings.Join(foot, "\n")}
	if header != "" {
		parts = append([]string{header}, parts...)
	}
	view := tea.NewView(strings.Join(parts, "\n"))
	view.AltScreen = true
	view.WindowTitle = "Aviary"
	if m, ok := top.(mouser); ok && m.mouse() {
		view.MouseMode = tea.MouseModeCellMotion
	}
	return view
}

// hintLine returns the keys of the top screen, and the keys that every
// screen takes.
func (a *app) hintLine() string {
	hints := a.top().hints()
	capturing := false
	if c, ok := a.top().(capturer); ok {
		capturing = c.capturing()
	}
	if !capturing {
		if _, ok := a.top().(helper); ok {
			hints = append(hints, hint{"?", "help"})
		}
		if len(a.stack) > 1 {
			hints = append(hints, hint{"esc", "back"})
		}
		hints = append(hints, hint{"q", "quit"})
	}
	line := func(hs []hint) string {
		parts := make([]string, len(hs))
		for i, h := range hs {
			parts[i] = keyStyle.Render(h.key) + " " + mutedStyle.Render(h.does)
		}
		return strings.Join(parts, mutedStyle.Render(" · "))
	}
	if ansi.StringWidth(line(hints)) <= a.width-2 {
		return line(hints)
	}
	// The hints do not fit: the keys that matter least go first, then the
	// last ones, and the line ends with the key that lists them all.
	more := hint{"?", "more"}
	_, helps := a.top().(helper)
	if capturing || !helps || slices.ContainsFunc(hints, func(h hint) bool { return h.key == "/help" }) {
		more = hint{}
	}
	for _, key := range []string{"q", "r", "?", "esc"} {
		if i := slices.IndexFunc(hints, func(h hint) bool { return h.key == key }); i >= 0 && len(hints) > 1 {
			hints = slices.Delete(hints, i, i+1)
			if ansi.StringWidth(line(hints)) <= a.width-2 {
				break
			}
		}
	}
	shown := func(hs []hint) []hint {
		if more.key != "" {
			return append(slices.Clone(hs), more)
		}
		return hs
	}
	for len(hints) > 1 && ansi.StringWidth(line(shown(hints))) > a.width-2 {
		if last := hints[len(hints)-1]; last.key == "/help" {
			hints = slices.Delete(hints, len(hints)-2, len(hints)-1)
		} else {
			hints = hints[:len(hints)-1]
		}
	}
	return cut(line(shown(hints)), a.width-2)
}

// leaveStatus takes down a failure when the screen changes, which stays
// until then. A notice goes by itself.
func (a *app) leaveStatus() {
	if a.status.failed {
		a.status = statusMsg{}
	}
}
