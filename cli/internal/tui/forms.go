package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	v1 "aviary/api/v1"
	"aviary/cli/internal/client"
)

// formScreen is a form that makes a request when the person completes it.
type formScreen struct {
	env  *env
	name string
	// build builds the form over the answers, again after a refused request,
	// so that the person can fix what was refused and send it again.
	build func() *huh.Form
	form  *huh.Form
	// headers, if not nil, are edited after the form, if withHeaders is nil
	// or says so, and editing reports that they are.
	headers     *headerList
	withHeaders func() bool
	editing     bool
	// check, if not nil, checks what the form gives before it is sent: it
	// says what it found, or nothing if it checked nothing, and whether all
	// is well. The person then sends it, or goes back to the form.
	check    func() (string, bool, error)
	checking bool
	// found is what the check said, while the person decides.
	found *found
	// keys, if not nil, takes a key before the form does, and returns the key
	// that the form takes in its place, which may be the same.
	keys func(tea.KeyPressMsg) tea.KeyPressMsg
	// checks, if not nil, are checks that go on while the form is open: the
	// form tells the fields when one ends, and waiting is set while it waits
	// for the next.
	checks  *checks
	waiting bool
	// created is the ID of what the request made, once it is made.
	created *string
	// snapshot, if not nil, returns the form's answers as one text, which
	// tells whether the person changed any since the form opened, at its
	// first key; and discarding is set while the form asks whether to leave
	// without them.
	snapshot   func() string
	opened     string
	discarding bool
	// multiline reports that the form has a field of many lines, and extra
	// are the keys of its own that its hints tell.
	multiline bool
	extra     []hint
	// send makes the request, and returns what to tell the person when it
	// is made.
	send    func() (string, error)
	sending bool
	// sent is set once the request is made, after which the form takes
	// nothing more.
	sent bool
}

// found is what a form's check found: what it says, and whether all is well.
type found struct {
	said string
	well bool
}

type (
	checkedMsg struct {
		said string
		well bool
		err  error
	}
	sentMsg struct {
		notice string
		err    error
	}
)

func (f *formScreen) title() string { return f.name }

// changedSince tells that what a form edits was replaced since it was read.
func changedSince() tea.Msg {
	return statusMsg{text: "Someone changed it since you opened it. esc, then open it again to see their version.", failed: true}
}

func (f *formScreen) init() tea.Cmd {
	f.form = f.build().WithKeyMap(formKeys()).WithTheme(huh.ThemeFunc(theme)).WithShowHelp(false)
	if f.waiting {
		return f.form.Init()
	}
	wait := f.checks.wait(f)
	f.waiting = wait != nil
	return tea.Batch(f.form.Init(), wait)
}

func (f *formScreen) capturing() bool { return true }

func (f *formScreen) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case checkEnded:
		// The form is told, so that its fields load their options again.
		next := f.checks.took(f)
		f.waiting = next != nil
		if f.form == nil || f.editing {
			return next
		}
		model, cmd := f.form.Update(msg)
		if form, ok := model.(*huh.Form); ok {
			f.form = form
		}
		return tea.Batch(next, cmd)
	case checkedMsg:
		f.checking = false
		switch {
		case msg.err != nil:
			return tea.Batch(refused(msg.err), f.init())
		case msg.said == "":
			return f.sendIt()
		}
		f.found = &found{msg.said, msg.well}
		return nil
	case sentMsg:
		f.sending = false
		if client.Changed(msg.err) {
			return tea.Batch(changedSince, f.init())
		}
		if msg.err != nil {
			return tea.Batch(refused(msg.err), f.init())
		}
		f.sent = true
		return tea.Sequence(told(msg.notice), back)
	case tea.KeyPressMsg:
		if f.discarding {
			f.discarding = false
			if shortcut(msg) == "y" {
				return back
			}
			return func() tea.Msg { return statusMsg{} }
		}
		if f.opened == "" && f.snapshot != nil && !f.editing {
			f.opened = f.snapshot()
		}
		if f.found != nil {
			switch shortcut(msg) {
			case "enter":
				f.found = nil
				return f.sendIt()
			case "esc":
				f.found = nil
				return f.init()
			}
			return nil
		}
		if msg.String() == "esc" && !f.editing {
			if f.snapshot != nil && f.opened != "" && f.snapshot() != f.opened && !f.checking && !f.sending && !f.sent {
				f.discarding = true
				return asked("Discard your changes? y discards, any other key keeps editing")
			}
			return back
		}
	}
	if f.checking || f.sending || f.sent || f.found != nil || f.discarding {
		return nil
	}
	if f.editing {
		cmd, step := f.headers.update(msg)
		switch step {
		case headersDone:
			f.editing = false
			return tea.Batch(cmd, f.proceed())
		case headersBack:
			f.editing = false
			return tea.Batch(cmd, f.init())
		}
		return cmd
	}
	if pressed, ok := msg.(tea.KeyPressMsg); ok && f.keys != nil {
		msg = f.keys(pressed)
	}
	model, cmd := f.form.Update(msg)
	if form, ok := model.(*huh.Form); ok {
		f.form = form
	}
	switch f.form.State {
	case huh.StateCompleted:
		if f.headers != nil && (f.withHeaders == nil || f.withHeaders()) {
			f.editing = true
			return cmd
		}
		return tea.Batch(cmd, f.proceed())
	case huh.StateAborted:
		return back
	}
	return cmd
}

// proceed checks what the form gives, if the form checks it, or sends it.
func (f *formScreen) proceed() tea.Cmd {
	if f.check == nil {
		return f.sendIt()
	}
	f.checking = true
	return func() tea.Msg {
		said, well, err := f.check()
		return toMsg{f, checkedMsg{said, well, err}}
	}
}

// sendIt returns the command that sends what the form gives.
func (f *formScreen) sendIt() tea.Cmd {
	f.sending = true
	return func() tea.Msg {
		notice, err := f.send()
		return toMsg{f, sentMsg{notice, err}}
	}
}

func (f *formScreen) view(width, height int) string {
	switch {
	case f.editing:
		return f.headers.view(width)
	case f.checking:
		return " " + mutedStyle.Render("Checking…")
	case f.sending:
		return " " + mutedStyle.Render("Sending…")
	case f.found != nil:
		lines := strings.Split(f.found.said, "\n")
		for i, line := range lines {
			lines[i] = " " + line
		}
		return strings.Join(lines, "\n")
	}
	lines := strings.Split(f.form.WithWidth(formWidth(width)).WithHeight(height).View(), "\n")
	for i, line := range lines {
		lines[i] = " " + line
	}
	return strings.Join(lines, "\n")
}

// serverNamesShown returns the name of each server as a choice of servers
// shows it: with the end of its ID where another server has its name, since
// Huh tells the options of a multiple choice apart by what they show.
func serverNamesShown(servers []v1.McpServer) []string {
	named := map[string]int{}
	for _, server := range servers {
		named[server.Name]++
	}
	names := make([]string, len(servers))
	for i, server := range servers {
		names[i] = server.Name
		if named[server.Name] > 1 {
			names[i] += " " + mutedStyle.Render("#"+server.ID[max(len(server.ID)-6, 0):])
		}
	}
	return names
}

// formWidth is the width of a form in a body of the width.
func formWidth(width int) int {
	return min(width-2, 100)
}

// optionIn cuts an option to a line of a form in a terminal of the width, less
// the cells that the field puts before it: Huh would wrap a longer one.
func optionIn(text string, width, before int) string {
	if width <= 0 {
		return text
	}
	return cut(text, formWidth(width)-before)
}

func (f *formScreen) hints() []hint {
	switch {
	case f.discarding:
		return []hint{{"y", "discard"}, {"any other key", "keep editing"}}
	case f.editing:
		return f.headers.hints()
	case f.found != nil && f.found.well:
		return []hint{{"enter", "save it"}, {"esc", "back to the form"}}
	case f.found != nil:
		return []hint{{"enter", "save it anyway"}, {"esc", "back to the form"}}
	}
	hints := []hint{{"enter", "next"}, {"shift+tab", "back a field"}}
	if f.multiline {
		hints = append(hints, hint{newLine(f.env), "new line"})
	}
	return append(append(hints, f.extra...), hint{"esc", "cancel"})
}

// snapshotOf returns a function that gives the answers, and the headers if
// there are any, as one text, to tell whether they changed.
func snapshotOf(answers any, headers *headerList) func() string {
	return func() string {
		text := fmt.Sprintf("%+v", answers)
		if headers != nil {
			encoded, _ := json.Marshal(headers.headers)
			text += string(encoded)
		}
		return text
	}
}

// formKeys are the keys of the forms: Huh's, with shift+enter for a new line
// in a field of many lines, where the terminal tells it from enter.
func formKeys() *huh.KeyMap {
	keys := huh.NewDefaultKeyMap()
	keys.Text.NewLine = key.NewBinding(key.WithKeys("shift+enter", "ctrl+j", "alt+enter"), key.WithHelp("shift+enter", "new line"))
	return keys
}

// required returns a check that a field is not empty.
func required(what string) func(string) error {
	return func(value string) error {
		if strings.TrimSpace(value) == "" {
			return errors.New("give " + what)
		}
		return nil
	}
}

// How a value is kept, as a form asks it.
const (
	keptPlain  = "plain"
	keptSecret = "secret"
	keptStore  = "store"
	keptStored = "stored"
	keptNone   = "none"
	keptToken  = "token"
)

// providerAnswers are the answers of a provider's form.
type providerAnswers struct {
	name, url, kept, key, storeKey string
}

// providerForm returns the form that registers a provider in the space, or
// changes had.
func providerForm(e *env, space v1.Space, had *v1.Provider) *formScreen {
	a := &providerAnswers{kept: keptNone}
	// opened is when the provider was last replaced as the form read it.
	var opened time.Time
	if had != nil {
		opened = had.UpdatedAt
	}
	made := new(string)
	var kept []v1.Header
	if had != nil {
		kept = had.Headers
	}
	headers := newHeaderList(kept, vaultOf(space) != nil)
	// given returns the provider that the form gives.
	given := func() (v1.Provider, error) {
		provider := v1.Provider{Space: space.Name, Name: strings.TrimSpace(a.name), URL: strings.TrimSpace(a.url)}
		provider.APIKey, provider.Auth = credentialOf(a.kept, a.key, a.storeKey)
		provider.Headers = headers.headers
		return provider, nil
	}
	title := "New model provider"
	if had != nil {
		title = "Change " + had.Name
		a.name, a.url = had.Name, had.URL
		switch {
		case had.Auth == v1.AuthUserToken:
			a.kept = keptToken
		case had.APIKey == nil:
		case had.APIKey.Secret != nil && had.APIKey.Secret.Key != "":
			a.kept, a.storeKey = keptStore, had.APIKey.Secret.Key
		case had.APIKey.Secret != nil:
			a.kept = keptStored
		default:
			a.kept, a.key = keptPlain, had.APIKey.Value
		}
	}
	options := []huh.Option[string]{
		huh.NewOption("No key", keptNone), huh.NewOption("A key in plain text", keptPlain),
		huh.NewOption("A key kept as a secret", keptSecret),
	}
	if had != nil && a.kept == keptStored {
		options = append(options, huh.NewOption("The stored key, as it is", keptStored))
	}
	if vaultOf(space) != nil {
		options = append(options, huh.NewOption("A key of the space's secret store", keptStore))
	}
	options = append(options, huh.NewOption("The token of each turn's sender", keptToken))
	return &formScreen{
		env:  e,
		name: title,
		build: func() *huh.Form {
			return huh.NewForm(
				huh.NewGroup(
					huh.NewInput().Title("Name").Value(&a.name).Validate(required("a name")),
					huh.NewInput().Title("URL").Description("The base URL of the model endpoint.").
						Placeholder("https://api.openai.com/v1").Value(&a.url).Validate(required("a URL")),
					huh.NewSelect[string]().Title("Key").Options(options...).Value(&a.kept),
				),
				huh.NewGroup(
					huh.NewInput().Title("Key").EchoMode(huh.EchoModePassword).Value(&a.key).Validate(required("the key")),
				).WithHideFunc(func() bool { return a.kept != keptPlain && a.kept != keptSecret }),
				huh.NewGroup(
					huh.NewInput().Title("Key of the secret store").Value(&a.storeKey).Validate(required("a key")),
				).WithHideFunc(func() bool { return a.kept != keptStore }),
			)
		},
		headers:  headers,
		created:  made,
		snapshot: snapshotOf(a, headers),
		check: func() (string, bool, error) {
			provider, err := given()
			if err != nil {
				return "", false, err
			}
			if had != nil {
				// Checked with the values that it keeps.
				provider.ID = had.ID
			}
			checked, err := checkProvider(e, provider)
			text, well, err := said(checked, err, "model", e.width-2)
			return text + saving(provider.Name, provider.URL, "Key", keyOf(provider), provider.Headers, e.width), well, err
		},
		send: func() (string, error) {
			provider, err := given()
			if err != nil {
				return "", err
			}
			if had == nil {
				var saved v1.Provider
				saved, err = e.api.CreateProvider(e.ctx, provider)
				*made = saved.ID
				return "Registered the model provider " + provider.Name + ".", err
			}
			provider.UpdatedAt = opened
			_, err = e.api.ReplaceProvider(e.ctx, had.ID, provider)
			return "Changed the model provider " + provider.Name + ".", err
		},
	}
}

// credentialOf returns a key, as a form's answers keep it, and the
// authorization that goes with it.
func credentialOf(kept, value, storeKey string) (*v1.Credential, string) {
	switch kept {
	case keptPlain:
		return &v1.Credential{Value: value}, ""
	case keptSecret:
		return &v1.Credential{Secret: &v1.Secret{Value: value}}, ""
	case keptStore:
		return &v1.Credential{Secret: &v1.Secret{Key: strings.TrimSpace(storeKey)}}, ""
	case keptStored:
		return &v1.Credential{Secret: &v1.Secret{Stored: true}}, ""
	case keptToken:
		return nil, v1.AuthUserToken
	}
	return nil, ""
}

// serverAnswers are the answers of an MCP server's form.
type serverAnswers struct {
	name, transport, url, auth, command, args, env string
}

// serverForm returns the form that registers an MCP server in the space, or
// changes had.
func serverForm(e *env, space v1.Space, had *v1.McpServer) *formScreen {
	a := &serverAnswers{transport: v1.TransportHTTP, auth: keptNone}
	// opened is when the server was last replaced as the form read it.
	var opened time.Time
	if had != nil {
		opened = had.UpdatedAt
	}
	made := new(string)
	var kept []v1.Header
	if had != nil {
		kept = had.Headers
	}
	headers := newHeaderList(kept, vaultOf(space) != nil)
	// given returns the server that the form gives.
	given := func() (v1.McpServer, error) {
		server := v1.McpServer{Space: space.Name, Name: strings.TrimSpace(a.name), Transport: a.transport}
		if a.transport == v1.TransportStdio {
			server.Command = strings.TrimSpace(a.command)
			server.Args = linesOf(a.args)
			server.Env, _ = envOf(a.env)
			return server, nil
		}
		server.URL = strings.TrimSpace(a.url)
		if a.auth == keptToken {
			server.Auth = v1.AuthUserToken
		}
		server.Headers = headers.headers
		return server, nil
	}
	title := "New MCP server"
	if had != nil {
		title = "Change " + had.Name
		a.name, a.transport, a.url, a.command = had.Name, had.Transport, had.URL, had.Command
		a.args = strings.Join(had.Args, "\n")
		var env []string
		for _, name := range slices.Sorted(maps.Keys(had.Env)) {
			env = append(env, name+"="+had.Env[name])
		}
		a.env = strings.Join(env, "\n")
		if had.Auth == v1.AuthUserToken {
			a.auth = keptToken
		}
	}
	isStdio := func() bool { return a.transport == v1.TransportStdio }
	return &formScreen{
		env:         e,
		name:        title,
		headers:     headers,
		withHeaders: func() bool { return !isStdio() },
		created:     made,
		multiline:   true,
		snapshot:    snapshotOf(a, headers),
		build: func() *huh.Form {
			return huh.NewForm(
				huh.NewGroup(
					huh.NewInput().Title("Name").Value(&a.name).Validate(required("a name")),
					huh.NewSelect[string]().Title("Transport").Options(
						huh.NewOption("At a URL, over Streamable HTTP", v1.TransportHTTP),
						huh.NewOption("A command that the harness runs in the sandbox, over stdio", v1.TransportStdio),
					).Value(&a.transport),
				),
				huh.NewGroup(
					huh.NewInput().Title("URL").Placeholder("https://mcp.example.com/mcp").Value(&a.url).Validate(required("a URL")),
					huh.NewSelect[string]().Title("Authorization").Options(
						huh.NewOption("The headers", keptNone), huh.NewOption("The token of each turn's sender", keptToken),
					).Value(&a.auth),
				).WithHideFunc(isStdio),
				huh.NewGroup(
					huh.NewInput().Title("Command").Placeholder("uvx").Value(&a.command).Validate(required("a command")),
					huh.NewText().Title("Arguments").Description("One a line.").Lines(3).Value(&a.args),
					huh.NewText().Title("Environment").Description("One a line, as NAME=value. It reaches the sandbox as it is: keep secrets out.").
						Lines(3).Value(&a.env).Validate(validEnv),
				).WithHideFunc(func() bool { return !isStdio() }),
			)
		},
		check: func() (string, bool, error) {
			if isStdio() {
				// The harness runs it in the sandbox.
				return "", true, nil
			}
			server, err := given()
			if err != nil {
				return "", false, err
			}
			if had != nil {
				// Checked with the values that it keeps.
				server.ID = had.ID
			}
			checked, err := checkServer(e, server)
			text, well, err := said(checked, err, "tool", e.width-2)
			auth := "the headers"
			if server.Auth == v1.AuthUserToken {
				auth = "the sender's token"
			}
			return text + saving(server.Name, server.URL, "Authorization", auth, server.Headers, e.width), well, err
		},
		send: func() (string, error) {
			server, err := given()
			if err != nil {
				return "", err
			}
			if had == nil {
				var saved v1.McpServer
				saved, err = e.api.CreateMcpServer(e.ctx, server)
				*made = saved.ID
				return "Registered the MCP server " + server.Name + ".", err
			}
			server.UpdatedAt = opened
			_, err = e.api.ReplaceMcpServer(e.ctx, had.ID, server)
			return "Changed the MCP server " + server.Name + ".", err
		},
	}
}

// saving returns what a check page says will be saved: the name, the URL,
// how the key or the authorization is kept, and the names of the headers.
func saving(name, url, how, kept string, headers []v1.Header, width int) string {
	var names []string
	for _, h := range headers {
		names = append(names, h.Name)
	}
	fields := []field{{"Name", name}, {"URL", url}, {how, kept}, {"Headers", orDash(strings.Join(names, ", "))}}
	return "\n\n" + headingStyle.Render("Will save") + "\n" + fieldsView(fields, width-4)
}

// linesOf returns the lines of the text that are not empty.
func linesOf(text string) []string {
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// envOf reads the environment field.
func envOf(text string) (map[string]string, error) {
	env := map[string]string{}
	for _, line := range linesOf(text) {
		name, value, found := strings.Cut(line, "=")
		if !found || strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("%q is not NAME=value", line)
		}
		env[strings.TrimSpace(name)] = value
	}
	if len(env) == 0 {
		return nil, nil
	}
	return env, nil
}

// validEnv checks the environment field.
func validEnv(text string) error {
	_, err := envOf(text)
	return err
}

// agentAnswers are the answers of an agent's form.
type agentAnswers struct {
	name, description, harness, provider, model, instructions string
	// chosen is the model chosen from those that the provider lists, or
	// typed if the model is typed.
	chosen  string
	servers []string
	a2ui    bool
}

// bound is what a field's options depend on, which Huh hashes to tell
// whether to load them again: a value that the field's answers hold, and the
// count of the checks that ended.
type bound struct {
	Of    *string
	Ended *int
}

// typed is the option of an agent's model that has the model typed.
const typed = "\x00typed"

// modelOptions returns the options of an agent's model: the models that the
// check of the provider found, after the agent's model if they do not have
// it, and last the option to type the model, which says why if none loaded.
func modelOptions(c *checks, provider, model string) []huh.Option[string] {
	checked, err, found, done := c.result(provider)
	var options []huh.Option[string]
	if model != "" && !slices.Contains(checked.Models, model) {
		options = append(options, huh.NewOption(model+"  "+mutedStyle.Render("the agent's"), model))
	}
	for _, name := range checked.Models {
		options = append(options, huh.NewOption(name, name))
	}
	other := "Type a model name"
	switch {
	case found && !done:
		other += "  " + mutedStyle.Render("checking…")
	case errors.Is(err, context.DeadlineExceeded):
		other += "  " + mutedStyle.Render("the provider was not checked in "+checkWait.String())
	case err != nil:
		other += "  " + mutedStyle.Render("the provider was not checked: "+explain(err))
	case checked.Models == nil && checked.Reached:
		other += "  " + warnStyle.Render("⚠ "+refusalShown(checked))
	case checked.Models == nil:
		other += "  " + errorStyle.Render("✗ "+checked.Reason)
	case len(checked.Models) == 0:
		other += "  " + warnStyle.Render("⚠ the provider lists no models")
	}
	return append(options, huh.NewOption(other, typed))
}

// agentForm returns the form that registers an agent in the space, from what
// a file gives if from is not nil, or changes had. h is what the space holds,
// of which the agent picks its provider and MCP servers, and harnesses are
// the installation's.
func agentForm(e *env, space v1.Space, h held, harnesses []string, had, from *v1.Agent) *formScreen {
	a := &agentAnswers{}
	// opened is when the agent was last replaced as the form read it.
	var opened time.Time
	if had != nil {
		opened = had.UpdatedAt
	}
	made := new(string)
	title := "New agent"
	source := from
	if had != nil {
		title, source = "Change "+had.Name, had
	}
	if source != nil {
		a.name, a.description, a.harness, a.provider = source.Name, source.Description, source.Harness, source.Provider
		a.model, a.instructions, a.servers = source.Model, source.Instructions, slices.Clone(source.McpServers)
		a.a2ui = source.A2UI
	}
	a.chosen = a.model
	model := a.model
	if a.harness == "" && len(harnesses) > 0 {
		a.harness = harnesses[0]
	}
	if a.provider == "" && len(h.providers) > 0 {
		a.provider = h.providers[0].ID
	}
	var harnessOptions []huh.Option[string]
	for _, harness := range harnesses {
		harnessOptions = append(harnessOptions, huh.NewOption(harness, harness))
	}
	// The providers and the servers are checked while the person fills the
	// form, and the options say what the checks found as each check ends.
	// The servers that the agent has are chosen once their options load.
	checked := checkAll(e, h)
	servers := slices.Clone(a.servers)
	providerOptions := func() []huh.Option[string] {
		var options []huh.Option[string]
		for _, p := range h.providers {
			// The field's border and the cursor come before an option.
			option := optionIn(p.Name+"  "+mutedStyle.Render(p.URL)+"  "+checked.label(p.ID, "model"), e.width, 4)
			options = append(options, huh.NewOption(option, p.ID))
		}
		return options
	}
	serverOptions := func() []huh.Option[string] {
		var options []huh.Option[string]
		names := serverNamesShown(h.servers)
		for i, s := range h.servers {
			status := mutedStyle.Render("stdio, runs in the sandbox")
			if s.Transport == v1.TransportHTTP {
				status = checked.label(s.ID, "tool")
			}
			// The field's border, the cursor and the mark come before an option.
			option := optionIn(names[i]+"  "+status, e.width, 6)
			options = append(options, huh.NewOption(option, s.ID).Selected(slices.Contains(servers, s.ID)))
		}
		return options
	}
	return &formScreen{
		env:       e,
		name:      title,
		created:   made,
		checks:    checked,
		multiline: true,
		snapshot:  snapshotOf(a, nil),
		build: func() *huh.Form {
			var harness huh.Field = huh.NewSelect[string]().Title("Harness").
				Description("What runs the agent in its sandbox. It does not change.").Options(harnessOptions...).Value(&a.harness)
			if had != nil {
				harness = huh.NewNote().Title("Harness").Description(had.Harness + ", which does not change")
			}
			return huh.NewForm(
				huh.NewGroup(
					huh.NewInput().Title("Name").Value(&a.name).Validate(required("a name")),
					huh.NewInput().Title("Description").Description("What the agent does, for its A2A card.").Value(&a.description),
					harness,
				),
				huh.NewGroup(
					huh.NewSelect[string]().Title("Model provider").OptionsFunc(providerOptions, &bound{&space.Name, &checked.ended}).Value(&a.provider),
				),
				// The provider is chosen in the group before, so it does not
				// change while its models load.
				huh.NewGroup(
					huh.NewSelect[string]().Title("Model").Description("The models that the provider lists. / filters them.").
						OptionsFunc(func() []huh.Option[string] { return modelOptions(checked, a.provider, model) }, &bound{&a.provider, &checked.ended}).
						Value(&a.chosen).Height(12),
				),
				huh.NewGroup(
					huh.NewInput().Title("Model").Description("The provider's name for the model.").Value(&a.model).Validate(required("a model")),
				).WithHideFunc(func() bool { return a.chosen != typed }),
				huh.NewGroup(
					// The height holds the title, the description and the options.
					huh.NewMultiSelect[string]().Title("MCP servers").Description("space or x picks a server.").
						OptionsFunc(serverOptions, &bound{&space.Name, &checked.ended}).Value(&a.servers).Height(min(len(h.servers), 10)+3),
				).WithHideFunc(func() bool { return len(h.servers) == 0 }),
				huh.NewGroup(
					huh.NewConfirm().Title("A2UI surfaces").
						Description("Lets the agent draw charts, tables and forms for clients that show them.").
						Affirmative("On").Negative("Off").Value(&a.a2ui),
				),
				huh.NewGroup(
					huh.NewText().Title("Instructions").Description("What the agent gets before every turn. "+newLine(e)+" starts a new line, ctrl+e opens $EDITOR.").
						Lines(10).Value(&a.instructions),
				),
			)
		},
		send: func() (string, error) {
			chosen := a.chosen
			if chosen == typed {
				chosen = strings.TrimSpace(a.model)
			}
			// What the form does not ask stays as it was.
			var agent v1.Agent
			if source != nil {
				agent = *source
			}
			agent.Space, agent.Name, agent.Description = space.Name, strings.TrimSpace(a.name), strings.TrimSpace(a.description)
			agent.Harness, agent.Provider, agent.Model = a.harness, a.provider, chosen
			agent.Instructions, agent.McpServers, agent.A2UI = a.instructions, a.servers, a.a2ui
			if had == nil {
				saved, err := e.api.CreateAgent(e.ctx, agent)
				*made = saved.ID
				return "Registered the agent " + agent.Name + ".", err
			}
			agent.Harness, agent.UpdatedAt = had.Harness, opened
			_, err := e.api.ReplaceAgent(e.ctx, had.ID, agent)
			return "Changed the agent " + agent.Name + ".", err
		},
	}
}

// resolved returns the agent with its provider and MCP servers by their IDs,
// as the API takes them, where a file may give the beginnings of the IDs or
// the names, as the CLI takes them.
func resolved(h held, agent v1.Agent) (v1.Agent, error) {
	var err error
	if agent.Provider != "" {
		agent.Provider, err = client.Find(h.providers, agent.Provider, "model provider",
			func(p v1.Provider) string { return p.ID }, func(p v1.Provider) string { return p.Name })
		if err != nil {
			return agent, err
		}
	}
	for i, ref := range agent.McpServers {
		agent.McpServers[i], err = client.Find(h.servers, ref, "MCP server",
			func(s v1.McpServer) string { return s.ID }, func(s v1.McpServer) string { return s.Name })
		if err != nil {
			return agent, err
		}
	}
	return agent, nil
}
