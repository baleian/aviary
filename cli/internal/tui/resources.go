package tui

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	v1 "aviary/api/v1"
)

// kind is a kind of resource that a space holds.
type kind int

const (
	agentsKind kind = iota
	providersKind
	serversKind
)

// listing is a screen that lists what a space holds of a kind, with the
// details of the one under the cursor.
type listing struct {
	env    *env
	space  v1.Space
	kind   kind
	held   held
	list   list
	loaded bool
	err    error
	// confirming is set while the listing asks whether to delete the
	// resource under the cursor.
	confirming bool
	// harnesses are the installation's, which a listing of agents loads for
	// their forms.
	harnesses []string
	// pending is the form of a resource that the listing opened, and focus
	// the ID of the resource that it registered, which the cursor goes to
	// once the listing loads.
	pending *formScreen
	focus   string
	// status is what the check of each provider and MCP server found, by
	// ID, as the table shows it, and begun the IDs whose check has begun.
	status map[string]string
	begun  map[string]bool
}

type listingLoaded struct {
	held      held
	harnesses []string
	// a2a is the address below which the agents are called over A2A, if
	// the listing learned it.
	a2a *string
	err error
}

// itemChecked is what the check of a provider or an MCP server found.
type itemChecked struct{ id, status string }

type deletedMsg struct {
	notice string
	err    error
}

func newAgents(e *env, space v1.Space) *listing {
	return &listing{env: e, space: space, kind: agentsKind}
}

func newProviders(e *env, space v1.Space) *listing {
	return &listing{env: e, space: space, kind: providersKind}
}

func newServers(e *env, space v1.Space) *listing {
	return &listing{env: e, space: space, kind: serversKind}
}

func (l *listing) title() string {
	return [...]string{"Agents", "Model providers", "MCP servers"}[l.kind]
}

func (l *listing) init() tea.Cmd { return l.load() }

func (l *listing) resume() tea.Cmd {
	if l.pending != nil {
		l.focus = *l.pending.created
		l.pending = nil
	}
	return l.load()
}

// open opens the form of a resource.
func (l *listing) open(form *formScreen) tea.Cmd {
	l.pending = form
	return push(form)
}

// focusOn puts the cursor on the resource with the ID.
func (l *listing) focusOn(id string) {
	var at int
	switch l.kind {
	case agentsKind:
		at = slices.IndexFunc(l.held.agents, func(a v1.Agent) bool { return a.ID == id })
	case providersKind:
		at = slices.IndexFunc(l.held.providers, func(p v1.Provider) bool { return p.ID == id })
	default:
		at = slices.IndexFunc(l.held.servers, func(s v1.McpServer) bool { return s.ID == id })
	}
	if at >= 0 {
		l.list.pick(at)
	}
}

func (l *listing) load() tea.Cmd {
	e, me, space, agents, known := l.env, l.env.me, l.space, l.kind == agentsKind, l.env.a2aKnown
	return func() tea.Msg {
		h, err := holdings(e, me, space)
		var harnesses []string
		var a2a *string
		if err == nil && agents {
			var listed []v1.Harness
			listed, err = e.api.Harnesses(e.ctx)
			for _, harness := range listed {
				harnesses = append(harnesses, harness.Name)
			}
			if !known && len(h.agents) > 0 {
				a2a = a2aOf(e, h.agents[0].ID)
			}
		}
		return toMsg{l, listingLoaded{held: h, harnesses: harnesses, a2a: a2a, err: err}}
	}
}

// a2aOf returns the address below which the agents are called over A2A, as
// the card of the agent with the ID names it: the same for every agent. An
// address of a port that the client forwarded is no one else's, and is
// returned as empty. It returns nil if the card does not say.
func a2aOf(e *env, agent string) *string {
	address, err := e.api.AgentAddress(e.ctx, agent)
	below, found := strings.CutSuffix(address, "/a2a/agents/"+agent)
	if err != nil || !found {
		return nil
	}
	if e.api.Forwarded && below == e.api.Address() {
		below = ""
	}
	return &below
}

// follow takes what changed in the space.
func (l *listing) follow(change spaceChange) tea.Cmd {
	event := change.event
	switch {
	case change.space != l.space.Name:
		return nil
	case event == nil:
		return l.load()
	case event.Space != nil:
		l.space = *event.Space
	case !l.held.apply(*event):
		return nil
	}
	l.fill()
	changed := ""
	switch {
	case event.Provider != nil:
		changed = event.Provider.ID
	case event.McpServer != nil:
		changed = event.McpServer.ID
	}
	if changed != "" {
		delete(l.begun, changed)
		delete(l.status, changed)
		return l.checkNew()
	}
	return nil
}

// checkNew returns the commands that check the providers or MCP servers that
// the listing has not checked, each telling its end as it comes.
func (l *listing) checkNew() tea.Cmd {
	e := l.env
	if l.begun == nil {
		l.begun, l.status = map[string]bool{}, map[string]string{}
	}
	var cmds []tea.Cmd
	begin := func(id string, check func() string) {
		if l.begun[id] {
			return
		}
		l.begun[id] = true
		cmds = append(cmds, func() tea.Msg { return toMsg{l, itemChecked{id, check()}} })
	}
	switch l.kind {
	case providersKind:
		for _, p := range l.held.providers {
			begin(p.ID, func() string { checked, err := checkProvider(e, p); return checkStatus(checked, err, "model") })
		}
	case serversKind:
		for _, s := range l.held.servers {
			if s.Transport == v1.TransportHTTP {
				begin(s.ID, func() string { checked, err := checkServer(e, s); return checkStatus(checked, err, "tool") })
			}
		}
	}
	return tea.Batch(cmds...)
}

// statusCell returns what the table shows of the check of a provider or MCP
// server: the status, or that the check goes on.
func (l *listing) statusCell(id string) string {
	if status, ok := l.status[id]; ok {
		return status
	}
	return mutedStyle.Render("…")
}

// count returns how many of the kind the space holds.
func (l *listing) count() int {
	return [...]int{len(l.held.agents), len(l.held.providers), len(l.held.servers)}[l.kind]
}

func (l *listing) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case listingLoaded:
		l.loaded, l.err = true, msg.err
		if msg.err != nil {
			return lost(msg.err)
		}
		l.held, l.harnesses = msg.held, msg.harnesses
		if msg.a2a != nil {
			l.env.a2a, l.env.a2aKnown = *msg.a2a, true
		}
		l.fill()
		if l.focus != "" {
			l.focusOn(l.focus)
			l.focus = ""
		}
		return l.checkNew()
	case itemChecked:
		if l.status == nil {
			// The listing was reloaded since the check began.
			return nil
		}
		l.status[msg.id] = msg.status
		l.fill()
	case deletedMsg:
		if msg.err != nil {
			return refused(msg.err)
		}
		return tea.Batch(told(msg.notice), l.load())
	case tea.KeyPressMsg:
		if l.confirming {
			l.confirming = false
			if shortcut(msg) == "y" {
				return l.delete()
			}
			return told("Kept it.")
		}
		if l.list.key(msg) {
			return nil
		}
		switch shortcut(msg) {
		case "enter":
			if l.kind == agentsKind && l.list.index() >= 0 {
				return push(newAgentScreen(l.env, l.space, l.held.agents[l.list.index()], l.held, l.harnesses))
			}
		case "r":
			l.status, l.begun = nil, nil
			return l.load()
		case "c":
			if l.kind == agentsKind && l.list.index() >= 0 {
				return push(newCall(l.env, l.held.agents[l.list.index()]))
			}
		case "y":
			if l.kind == agentsKind && l.list.index() >= 0 {
				address := l.env.a2a + "/a2a/agents/" + l.held.agents[l.list.index()].ID
				return tea.Batch(tea.SetClipboard(address), told("Copied "+address))
			}
		case "n":
			return l.change(false)
		case "e":
			return l.change(true)
		case "@":
			if l.kind == agentsKind {
				return l.fromFile()
			}
		case "d":
			if l.list.index() < 0 {
				return nil
			}
			if !edits(l.env.me, l.space) {
				return l.refuse()
			}
			if users := l.usedBy(); len(users) > 0 {
				text := "The agents " + strings.Join(users, ", ") + " use it: change them first."
				if len(users) == 1 {
					text = "The agent " + users[0] + " uses it: change it first."
				}
				return func() tea.Msg { return statusMsg{text: text, failed: true} }
			}
			l.confirming = true
			return asked("Delete " + l.name() + "?" + l.opens() + " y deletes it, any other key keeps it.")
		}
	}
	return nil
}

// noun names the kind of resource.
func (l *listing) noun() string {
	return [...]string{"agent", "model provider", "MCP server"}[l.kind]
}

// opens tells, for an agent with sessions that go on, that they end with it.
func (l *listing) opens() string {
	if l.kind != agentsKind {
		return ""
	}
	switch open := l.held.agents[l.list.index()].OpenSessions; open {
	case 0:
		return ""
	case 1:
		return " Its 1 open session ends."
	default:
		return fmt.Sprintf(" Its %d open sessions end.", open)
	}
}

// name names the resource under the cursor.
func (l *listing) name() string {
	at := l.list.index()
	switch l.kind {
	case agentsKind:
		return `the agent "` + l.held.agents[at].Name + `"`
	case providersKind:
		return `the model provider "` + l.held.providers[at].Name + `"`
	}
	return `the MCP server "` + l.held.servers[at].Name + `"`
}

// usedBy returns the names of the agents that use the provider or MCP
// server under the cursor.
func (l *listing) usedBy() []string {
	at := l.list.index()
	switch l.kind {
	case providersKind:
		return l.held.agentsOf(func(a v1.Agent) bool { return a.Provider == l.held.providers[at].ID })
	case serversKind:
		return l.held.agentsOf(func(a v1.Agent) bool { return slices.Contains(a.McpServers, l.held.servers[at].ID) })
	}
	return nil
}

// agentsOf returns the names of the agents that match.
func (h held) agentsOf(match func(v1.Agent) bool) []string {
	var names []string
	for _, a := range h.agents {
		if match(a) {
			names = append(names, a.Name)
		}
	}
	return names
}

// refuse tells a caller who does not edit the space that it may not change
// what the space holds.
func (l *listing) refuse() tea.Cmd {
	return func() tea.Msg {
		return statusMsg{text: "Refused: only the space's editors register and change its " + l.noun() + "s.", failed: true}
	}
}

// change opens the form that registers a resource, or changes the one under
// the cursor.
func (l *listing) change(existing bool) tea.Cmd {
	if existing && l.list.index() < 0 {
		return nil
	}
	if !edits(l.env.me, l.space) {
		return l.refuse()
	}
	at := l.list.index()
	switch l.kind {
	case providersKind:
		if existing {
			return l.open(providerForm(l.env, l.space, &l.held.providers[at]))
		}
		return l.open(providerForm(l.env, l.space, nil))
	case serversKind:
		if existing {
			return l.open(serverForm(l.env, l.space, &l.held.servers[at]))
		}
		return l.open(serverForm(l.env, l.space, nil))
	}
	if len(l.held.providers) == 0 {
		return told("Register a model provider in the space first: an agent's model is a provider's.")
	}
	if existing {
		return l.open(agentForm(l.env, l.space, l.held, l.harnesses, &l.held.agents[at], nil))
	}
	return l.open(agentForm(l.env, l.space, l.held, l.harnesses, nil, nil))
}

// fromFile picks a file of an agent, in YAML or JSON as aviary agents create
// -f takes it, and opens the form of a new agent with what the file gives.
func (l *listing) fromFile() tea.Cmd {
	if !edits(l.env.me, l.space) {
		return l.refuse()
	}
	return push(newFilePicker("an agent in YAML or JSON", func(path string) tea.Cmd {
		var agent v1.Agent
		if err := decodeFile(path, &agent); err != nil {
			return refused(fmt.Errorf("%s: %w", filepath.Base(path), err))
		}
		agent, err := resolved(l.held, agent)
		if err != nil {
			return refused(fmt.Errorf("%s: %w", filepath.Base(path), err))
		}
		return tea.Sequence(back, l.open(agentForm(l.env, l.space, l.held, l.harnesses, nil, &agent)))
	}))
}

// delete deletes the resource under the cursor.
func (l *listing) delete() tea.Cmd {
	e, at, name := l.env, l.list.index(), l.name()
	var del func() error
	switch l.kind {
	case agentsKind:
		id := l.held.agents[at].ID
		del = func() error { return e.api.DeleteAgent(e.ctx, id) }
	case providersKind:
		id := l.held.providers[at].ID
		del = func() error { return e.api.DeleteProvider(e.ctx, id) }
	case serversKind:
		id := l.held.servers[at].ID
		del = func() error { return e.api.DeleteMcpServer(e.ctx, id) }
	}
	return func() tea.Msg {
		err := del()
		return toMsg{l, deletedMsg{"Deleted " + name + ".", err}}
	}
}

// fill lays out the listed resources as the rows of a table.
func (l *listing) fill() {
	var cells [][]string
	var ids []string
	switch l.kind {
	case agentsKind:
		// Only the editors list the providers, whose names the column shows.
		named := edits(l.env.me, l.space)
		heads := []string{"Agent", "Harness", "Model", "Model provider", "Open sessions"}
		for _, a := range l.held.agents {
			open := ""
			if a.OpenSessions > 0 {
				open = strconv.Itoa(a.OpenSessions)
			}
			ids = append(ids, a.ID)
			if named {
				cells = append(cells, []string{a.Name, a.Harness, a.Model, mutedStyle.Render(l.held.providerName(a.Provider)), open})
			} else {
				cells = append(cells, []string{a.Name, a.Harness, a.Model, open})
			}
		}
		flex := 3
		if !named {
			heads, flex = append(heads[:3:3], heads[4]), 2
		}
		l.list.setTable(heads, cells, flex, ids)
	case providersKind:
		for _, p := range l.held.providers {
			ids = append(ids, p.ID)
			cells = append(cells, []string{p.Name, p.URL, mutedStyle.Render(keyBrief(p)), l.statusCell(p.ID)})
		}
		l.list.setTable([]string{"Model provider", "URL", "Key", "Status"}, cells, 1, ids)
	case serversKind:
		names := serverNamesShown(l.held.servers)
		for i, s := range l.held.servers {
			where, status := s.URL, l.statusCell(s.ID)
			if s.Transport == v1.TransportStdio {
				where, status = strings.Join(append([]string{s.Command}, s.Args...), " "), mutedStyle.Render("stdio")
			}
			ids = append(ids, s.ID)
			cells = append(cells, []string{names[i], s.Transport, mutedStyle.Render(where), status})
		}
		l.list.setTable([]string{"MCP server", "Transport", "Where", "Status"}, cells, 2, ids)
	}
}

// details returns the fields of the resource under the cursor.
func (l *listing) details() []field {
	at := l.list.index()
	switch l.kind {
	case agentsKind:
		return agentFields(l.held, l.held.agents[at], l.env.a2a)
	case providersKind:
		return providerFields(l.held, l.held.providers[at])
	}
	return serverFields(l.held, l.held.servers[at])
}

func (l *listing) view(width, height int) string {
	switch {
	case l.err != nil:
		return errorView(l.err, width)
	case !l.loaded:
		return " " + mutedStyle.Render("Loading…")
	case l.count() == 0:
		return " " + mutedStyle.Render(l.empty())
	}
	if l.list.index() < 0 {
		return l.list.view(width-1, height)
	}
	// The details come first, and the list has the lines that they leave.
	box := boxed(fieldsView(l.details(), width-6), width-2)
	rows := max(height-strings.Count(box, "\n")-2, 4)
	return strings.Join([]string{l.list.view(width-1, rows), "", box}, "\n")
}

// empty says that the space holds none of the kind, and why the caller might
// not see some.
func (l *listing) empty() string {
	none := [...]string{"The space has no agents.", "The space has no model providers.", "The space has no MCP servers."}[l.kind]
	if l.kind != agentsKind && !edits(l.env.me, l.space) {
		return "Only the space's editors see its model providers and MCP servers."
	}
	return none
}

func (l *listing) hints() []hint {
	if l.confirming {
		return []hint{{"y", "delete"}, {"any other key", "keep"}}
	}
	if l.list.filtering {
		return filterHints()
	}
	hints := []hint{{"↑↓", "move"}, {"/", "filter"}}
	if l.kind == agentsKind {
		hints = append([]hint{{"enter", "open"}}, hints...)
		hints = append(hints, hint{"c", "call it"}, hint{"y", "copy A2A address"})
	}
	if edits(l.env.me, l.space) {
		hints = append(hints, hint{"n", "new"}, hint{"e", "edit"}, hint{"d", "delete"})
		if l.kind == agentsKind {
			hints = append(hints, hint{"@", "from a file"})
		}
	}
	return append(hints, hint{"r", "reload"})
}

func (l *listing) help() []helpSection {
	keys := []hint{{"/", "filter by name: enter opens the row, esc clears"}, {"r", "reload"}}
	if l.kind == agentsKind {
		keys = append([]hint{{"enter", "open the agent under the cursor"}, {"c", "how to call the agent over A2A"}, {"y", "copy the agent's A2A address"}}, keys...)
	}
	if edits(l.env.me, l.space) {
		keys = append(keys, hint{"n", "register one"}, hint{"e", "change the one under the cursor"}, hint{"d", "delete the one under the cursor"})
		if l.kind == agentsKind {
			keys = append(keys, hint{"@", "register an agent from a YAML or JSON file"})
		}
	}
	return helpOf(l.title(), keys, true)
}

func (l *listing) capturing() bool { return l.confirming || l.list.filtering }

// providerName returns the name of the provider with the ID, or empty if
// the caller does not see it.
func (h held) providerName(id string) string {
	for _, p := range h.providers {
		if p.ID == id {
			return p.Name
		}
	}
	return ""
}

// modelOf returns the agent's model, and its provider's name if the caller
// sees it.
func (h held) modelOf(a v1.Agent) string {
	if name := h.providerName(a.Provider); name != "" {
		return a.Model + mutedStyle.Render(" of ") + name
	}
	return a.Model
}

// serverNames returns the names of the MCP servers with the IDs, or how many
// they are if the caller sees none of them.
func (h held) serverNames(a v1.Agent) []string {
	var names []string
	shown := serverNamesShown(h.servers)
	for _, id := range a.McpServers {
		for i, s := range h.servers {
			if s.ID == id {
				names = append(names, shown[i])
			}
		}
	}
	if len(names) == 0 && len(a.McpServerNames) > 0 {
		// The caller cannot list the servers, and the agent tells their names.
		return a.McpServerNames
	}
	if len(names) == 0 && len(a.McpServers) > 0 {
		return []string{strconv.Itoa(len(a.McpServers))}
	}
	return names
}

// short returns the beginning of an ID.
func short(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

// field is a labeled value of a resource.
type field struct{ label, value string }

// fieldsView renders the fields as aligned rows in width cells, a long value
// wrapped below its label.
func fieldsView(fields []field, width int) string {
	labels := 0
	for _, f := range fields {
		labels = max(labels, ansi.StringWidth(f.label))
	}
	room := max(width-labels-2, 10)
	var lines []string
	for _, f := range fields {
		label := f.label
		for _, line := range strings.Split(f.value, "\n") {
			for _, wrapped := range strings.Split(ansi.Wrap(line, room, ""), "\n") {
				lines = append(lines, mutedStyle.Render(pad(label, labels+1))+" "+wrapped)
				label = ""
			}
		}
	}
	return strings.Join(lines, "\n")
}

// boxed draws a box of width cells around the text, a cell in from the
// left.
func boxed(text string, width int) string {
	return boxStyle.MarginLeft(1).Width(max(width, 10)).Render(text)
}

// when returns a time as a person reads it.
func when(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Local().Format("2006-01-02 15:04")
}

// ago says how long ago a time was, as a person reads it.
func ago(t time.Time) string {
	since := time.Since(t)
	switch {
	case t.IsZero():
		return "-"
	case since < time.Minute:
		return "just now"
	case since < time.Hour:
		return fmt.Sprintf("%dm ago", int(since.Minutes()))
	case since < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(since.Hours()))
	case since < 14*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(since.Hours()/24))
	}
	return t.Local().Format("2006-01-02")
}

// valueOf describes a value that the egress gateway puts into requests: in
// plain text, a stored secret, or a key of the space's secret store.
func valueOf(c v1.Credential) string {
	switch {
	case c.Secret != nil && c.Secret.Key != "":
		return "key " + c.Secret.Key + " of the secret store"
	case c.Secret != nil:
		return "secret, stored"
	}
	return c.Value
}

// keyOf describes a provider's key without showing one in plain text.
func keyOf(p v1.Provider) string {
	switch {
	case p.Auth == v1.AuthUserToken:
		return "the sender's token"
	case p.APIKey == nil:
		return "no key"
	case p.APIKey.Secret != nil:
		return valueOf(*p.APIKey)
	}
	return "plain text …" + tail(p.APIKey.Value)
}

// keyBrief describes a provider's key in a few words.
func keyBrief(p v1.Provider) string {
	switch {
	case p.Auth == v1.AuthUserToken:
		return "sender's token"
	case p.APIKey == nil:
		return "no key"
	case p.APIKey.Secret != nil && p.APIKey.Secret.Key != "":
		return "store: " + p.APIKey.Secret.Key
	case p.APIKey.Secret != nil:
		return "stored secret"
	}
	return "plain …" + tail(p.APIKey.Value)
}

// tail returns the last four characters of a value.
func tail(value string) string {
	runes := []rune(value)
	return string(runes[max(len(runes)-4, 0):])
}

// headersOf describes headers, a line each.
func headersOf(headers []v1.Header) string {
	if len(headers) == 0 {
		return "none"
	}
	var lines []string
	for _, h := range headers {
		lines = append(lines, h.Name+": "+valueOf(h.Credential))
	}
	return strings.Join(lines, "\n")
}

// usedByNames says which agents use a provider or MCP server, by their names.
func usedByNames(names []string) string {
	if len(names) == 0 {
		return mutedStyle.Render("none")
	}
	return strings.Join(names, ", ")
}

func providerFields(h held, p v1.Provider) []field {
	used := h.agentsOf(func(a v1.Agent) bool { return a.Provider == p.ID })
	return []field{
		{"Name", headingStyle.Render(p.Name)}, {"ID", p.ID}, {"URL", p.URL}, {"Key", keyOf(p)},
		{"Headers", headersOf(p.Headers)}, {"Used by", usedByNames(used)}, {"Created", when(p.CreatedAt)}, {"Updated", when(p.UpdatedAt)},
	}
}

func serverFields(h held, s v1.McpServer) []field {
	fields := []field{{"Name", headingStyle.Render(s.Name)}, {"ID", s.ID}, {"Transport", s.Transport}}
	if s.Transport == v1.TransportStdio {
		var env []string
		for _, name := range slices.Sorted(maps.Keys(s.Env)) {
			env = append(env, name+"="+s.Env[name])
		}
		fields = append(fields, field{"Command", s.Command}, field{"Arguments", orDash(strings.Join(s.Args, " "))},
			field{"Environment", orDash(strings.Join(env, "\n"))})
	} else {
		auth := "the headers"
		if s.Auth == v1.AuthUserToken {
			auth = "the sender's token"
		}
		fields = append(fields, field{"URL", s.URL}, field{"Headers", headersOf(s.Headers)}, field{"Authorization", auth})
	}
	used := h.agentsOf(func(a v1.Agent) bool { return slices.Contains(a.McpServers, s.ID) })
	return append(fields, field{"Used by", usedByNames(used)}, field{"Created", when(s.CreatedAt)}, field{"Updated", when(s.UpdatedAt)})
}

// instructionsShown is how many lines of an agent's instructions its details
// show.
const instructionsShown = 5

// agentFields returns the agent's fields. a2a is the address below which
// the agents are called over A2A, or empty for the API's path alone.
func agentFields(h held, a v1.Agent, a2a string) []field {
	instructions := mutedStyle.Render("none")
	if text := strings.TrimSpace(a.Instructions); text != "" {
		lines := strings.Split(text, "\n")
		if len(lines) > instructionsShown {
			lines = append(lines[:instructionsShown], mutedStyle.Render("…"))
		}
		instructions = strings.Join(lines, "\n")
	}
	address := a2a + "/a2a/agents/" + a.ID
	if a2a == "" {
		address += mutedStyle.Render("  (below the API's address)")
	}
	model := a.Model
	if name := h.providerName(a.Provider); name != "" {
		model += mutedStyle.Render(" · provider ") + name
	}
	return []field{
		{"Name", headingStyle.Render(a.Name)}, {"ID", a.ID}, {"A2A address", address},
		{"Description", orDash(a.Description)},
		{"Harness", a.Harness}, {"Model", model},
		{"MCP servers", orDash(strings.Join(h.serverNames(a), ", "))},
		{"Instructions", instructions}, {"Created", when(a.CreatedAt)},
	}
}

// secretStore is the secret store that a space declares: where it is, and
// which of its keys the space's providers and MCP servers name.
type secretStore struct {
	env    *env
	space  v1.Space
	held   held
	loaded bool
	err    error
	// check is what the Supervisor found as it read the store, for the
	// space's editors, and checkErr is why it could not tell.
	check    *v1.SecretStoreCheck
	checkErr error
}

// storeChecked is the result of a check of the secret store.
type storeChecked struct {
	check v1.SecretStoreCheck
	err   error
}

func newSecretStore(e *env, space v1.Space) *secretStore {
	return &secretStore{env: e, space: space}
}

func (s *secretStore) title() string { return "Secret store" }

func (s *secretStore) init() tea.Cmd {
	e, me, space := s.env, s.env.me, s.space
	load := func() tea.Msg {
		h, err := holdings(e, me, space)
		return toMsg{s, listingLoaded{held: h, err: err}}
	}
	return tea.Batch(load, s.verify())
}

// verify reads the store as the turns' requests would, for those who edit the
// space.
func (s *secretStore) verify() tea.Cmd {
	if vaultOf(s.space) == nil || !edits(s.env.me, s.space) {
		return nil
	}
	e, name := s.env, s.space.Name
	return func() tea.Msg {
		check, err := e.api.CheckSecretStore(e.ctx, name)
		return toMsg{s, storeChecked{check, err}}
	}
}

func (s *secretStore) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case listingLoaded:
		s.loaded, s.err, s.held = true, msg.err, msg.held
	case storeChecked:
		s.check, s.checkErr = &msg.check, msg.err
		if msg.err != nil {
			s.check = nil
		}
	case tea.KeyPressMsg:
		if shortcut(msg) == "r" {
			s.check, s.checkErr = nil, nil
			return s.verify()
		}
	}
	return nil
}

func (s *secretStore) view(width, height int) string {
	vault := vaultOf(s.space)
	if vault == nil {
		return " " + mutedStyle.Render("The space declares no secret store. Its providers and MCP servers keep their values in plain text or stored as secrets.")
	}
	lines := []string{
		boxed(fieldsView([]field{
			{"Kind", "Vault or OpenBao, KV version 2"}, {"Address", vault.Address}, {"Mount", vault.Mount}, {"Path", vault.Path},
		}, width-6), width-2),
	}
	switch {
	case s.checkErr != nil:
		lines = append(lines, " "+warnStyle.Render("Could not check the store: "+s.checkErr.Error()))
	case s.check != nil && s.check.Reached:
		lines = append(lines, " "+goodStyle.Render("✓ Reached the store"))
	case s.check != nil:
		lines = append(lines, " "+errorStyle.Render(cut("✗ Did not reach the store: "+s.check.Reason, width-2)))
	}
	lines = append(lines, "", " "+headingStyle.Render("Keys that the space's values name"))
	switch {
	case s.err != nil:
		lines = append(lines, errorView(s.err, width))
	case !s.loaded:
		lines = append(lines, " "+mutedStyle.Render("Loading…"))
	default:
		named := s.held.keysNamed()
		if len(named) == 0 {
			lines = append(lines, " "+mutedStyle.Render("None of the values that you see name a key."))
		}
		for _, n := range named {
			mark := "  "
			if s.check != nil {
				mark = errorStyle.Render("✗ ")
				for _, have := range s.check.Keys {
					if have.Key == n.key && have.Present {
						mark = goodStyle.Render("✓ ")
					}
				}
			}
			lines = append(lines, "  "+mark+pad(n.key, 20)+mutedStyle.Render(n.by))
		}
	}
	lines = append(lines, "", " "+mutedStyle.Render("The space's declaration sets its secret store: change it there."))
	return strings.Join(lines, "\n")
}

func (s *secretStore) hints() []hint {
	if vaultOf(s.space) == nil || !edits(s.env.me, s.space) {
		return nil
	}
	return []hint{{"r", "check again"}}
}

// keyNamed is a key of the secret store that a value names.
type keyNamed struct{ key, by string }

// keysNamed returns the keys of the secret store that the providers and MCP
// servers name, and what names each.
func (h held) keysNamed() []keyNamed {
	var named []keyNamed
	add := func(c *v1.Credential, by string) {
		if c != nil && c.Secret != nil && c.Secret.Key != "" {
			named = append(named, keyNamed{c.Secret.Key, by})
		}
	}
	for _, p := range h.providers {
		add(p.APIKey, fmt.Sprintf("key of the provider %s", p.Name))
		for _, header := range p.Headers {
			add(&header.Credential, fmt.Sprintf("header %s of the provider %s", header.Name, p.Name))
		}
	}
	for _, s := range h.servers {
		for _, header := range s.Headers {
			add(&header.Credential, fmt.Sprintf("header %s of the MCP server %s", header.Name, s.Name))
		}
	}
	slices.SortStableFunc(named, func(a, b keyNamed) int { return strings.Compare(a.key, b.key) })
	return named
}
