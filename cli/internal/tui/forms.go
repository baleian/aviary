package tui

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/huh/v2"

	v1 "aviary/api/v1"
	"aviary/cli/internal/client"
)

// formScreen is a form that makes a request when the person completes it.
type formScreen struct {
	name string
	// build builds the form over the answers, again after a refused request,
	// so that the person can fix what was refused and send it again.
	build func() *huh.Form
	form  *huh.Form
	// send makes the request, and returns what to tell the person when it
	// is made.
	send    func() (string, error)
	sending bool
	// sent is set once the request is made, after which the form takes
	// nothing more.
	sent bool
}

type sentMsg struct {
	notice string
	err    error
}

func (f *formScreen) title() string { return f.name }

func (f *formScreen) init() tea.Cmd {
	f.form = f.build().WithTheme(huh.ThemeFunc(huh.ThemeCharm)).WithShowHelp(false)
	return f.form.Init()
}

func (f *formScreen) capturing() bool { return true }

func (f *formScreen) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case sentMsg:
		f.sending = false
		if msg.err != nil {
			return tea.Batch(refused(msg.err), f.init())
		}
		f.sent = true
		return tea.Sequence(told(msg.notice), back)
	case tea.KeyPressMsg:
		if msg.String() == "esc" {
			return back
		}
	}
	if f.sending || f.sent {
		return nil
	}
	model, cmd := f.form.Update(msg)
	if form, ok := model.(*huh.Form); ok {
		f.form = form
	}
	switch f.form.State {
	case huh.StateCompleted:
		f.sending = true
		return tea.Batch(cmd, func() tea.Msg {
			notice, err := f.send()
			return toMsg{f, sentMsg{notice, err}}
		})
	case huh.StateAborted:
		return back
	}
	return cmd
}

func (f *formScreen) view(width, height int) string {
	if f.sending {
		return " " + mutedStyle.Render("Sending…")
	}
	lines := strings.Split(f.form.WithWidth(min(width-2, 100)).WithHeight(height).View(), "\n")
	for i, line := range lines {
		lines[i] = " " + line
	}
	return strings.Join(lines, "\n")
}

func (f *formScreen) hints() []hint {
	return []hint{{"enter", "next"}, {"shift+tab", "back a field"}, {"ctrl+j", "new line"}, {"esc", "cancel"}}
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

// headerHelp tells how the headers field takes headers.
const headerHelp = "One a line, as name: value. (secret) value keeps the value as a secret, (store) key names a key of the space's secret store, and (stored) keeps a stored secret."

// headersText writes headers as the headers field takes them.
func headersText(headers []v1.Header) string {
	var lines []string
	for _, h := range headers {
		value := h.Value
		switch {
		case h.Secret != nil && h.Secret.Key != "":
			value = "(store) " + h.Secret.Key
		case h.Secret != nil:
			value = "(stored)"
		}
		lines = append(lines, h.Name+": "+value)
	}
	return strings.Join(lines, "\n")
}

// headersOfText reads the headers field.
func headersOfText(text string) ([]v1.Header, error) {
	var headers []v1.Header
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		name, value, found := strings.Cut(line, ":")
		name, value = strings.TrimSpace(name), strings.TrimSpace(value)
		if !found || name == "" {
			return nil, fmt.Errorf("%q is not name: value", line)
		}
		header := v1.Header{Name: name}
		switch {
		case value == "(stored)":
			header.Secret = &v1.Secret{Stored: true}
		case strings.HasPrefix(value, "(secret)"):
			header.Secret = &v1.Secret{Value: strings.TrimSpace(strings.TrimPrefix(value, "(secret)"))}
		case strings.HasPrefix(value, "(store)"):
			header.Secret = &v1.Secret{Key: strings.TrimSpace(strings.TrimPrefix(value, "(store)"))}
		default:
			header.Value = value
		}
		headers = append(headers, header)
	}
	return headers, nil
}

// validHeaders checks the headers field.
func validHeaders(text string) error {
	_, err := headersOfText(text)
	return err
}

// providerAnswers are the answers of a provider's form.
type providerAnswers struct {
	name, url, kept, key, storeKey, headers string
}

// providerForm returns the form that registers a provider in the space, or
// changes had.
func providerForm(e *env, space v1.Space, had *v1.Provider) *formScreen {
	a := &providerAnswers{kept: keptNone}
	title := "New model provider"
	if had != nil {
		title = "Change " + had.Name
		a.name, a.url, a.headers = had.Name, had.URL, headersText(had.Headers)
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
				huh.NewGroup(
					huh.NewText().Title("Headers").Description(headerHelp).Lines(4).Value(&a.headers).Validate(validHeaders),
				),
			)
		},
		send: func() (string, error) {
			provider := v1.Provider{Space: space.Name, Name: strings.TrimSpace(a.name), URL: strings.TrimSpace(a.url)}
			provider.APIKey, provider.Auth = credentialOf(a.kept, a.key, a.storeKey)
			var err error
			if provider.Headers, err = headersOfText(a.headers); err != nil {
				return "", err
			}
			if had == nil {
				_, err = e.api.CreateProvider(e.ctx, provider)
				return "Registered the model provider " + provider.Name + ".", err
			}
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
	name, transport, url, headers, auth, command, args, env string
}

// serverForm returns the form that registers an MCP server in the space, or
// changes had.
func serverForm(e *env, space v1.Space, had *v1.McpServer) *formScreen {
	a := &serverAnswers{transport: v1.TransportHTTP, auth: keptNone}
	title := "New MCP server"
	if had != nil {
		title = "Change " + had.Name
		a.name, a.transport, a.url, a.headers, a.command = had.Name, had.Transport, had.URL, headersText(had.Headers), had.Command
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
		name: title,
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
					huh.NewText().Title("Headers").Description(headerHelp).Lines(3).Value(&a.headers).Validate(validHeaders),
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
		send: func() (string, error) {
			server := v1.McpServer{Space: space.Name, Name: strings.TrimSpace(a.name), Transport: a.transport}
			if isStdio() {
				server.Command = strings.TrimSpace(a.command)
				server.Args = linesOf(a.args)
				server.Env, _ = envOf(a.env)
			} else {
				server.URL = strings.TrimSpace(a.url)
				var err error
				if server.Headers, err = headersOfText(a.headers); err != nil {
					return "", err
				}
				if a.auth == keptToken {
					server.Auth = v1.AuthUserToken
				}
			}
			var err error
			if had == nil {
				_, err = e.api.CreateMcpServer(e.ctx, server)
				return "Registered the MCP server " + server.Name + ".", err
			}
			_, err = e.api.ReplaceMcpServer(e.ctx, had.ID, server)
			return "Changed the MCP server " + server.Name + ".", err
		},
	}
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
}

// typed is the option of an agent's model that has the model typed.
const typed = "\x00typed"

// modelsWait is how long the models of a provider may take to load.
const modelsWait = 12 * time.Second

// modelOptions returns the options of an agent's model: the models that the
// provider lists, after the agent's model if they do not have it, and last
// the option to type the model, which says why if none loaded.
func modelOptions(e *env, provider v1.Provider, model string) []huh.Option[string] {
	ctx, cancel := context.WithTimeout(e.ctx, modelsWait)
	defer cancel()
	checked, err := e.api.CheckProvider(ctx, provider)
	var options []huh.Option[string]
	if model != "" && !slices.Contains(checked.Models, model) {
		options = append(options, huh.NewOption(model+"  "+mutedStyle.Render("the agent's"), model))
	}
	for _, name := range checked.Models {
		options = append(options, huh.NewOption(name, name))
	}
	other := "Type a model name"
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		other += "  " + mutedStyle.Render("the provider was not checked in "+modelsWait.String())
	case err != nil:
		other += "  " + mutedStyle.Render("the provider was not checked: "+explain(err))
	case checked.Models == nil:
		other += "  " + mutedStyle.Render(checked.Reason)
	case len(checked.Models) == 0:
		other += "  " + mutedStyle.Render("the provider lists none")
	}
	return append(options, huh.NewOption(other, typed))
}

// providerIn returns the provider with the ID of those that the space holds.
func (h held) providerIn(id string) v1.Provider {
	for _, provider := range h.providers {
		if provider.ID == id {
			return provider
		}
	}
	return v1.Provider{ID: id}
}

// agentForm returns the form that registers an agent in the space, from what
// a file gives if from is not nil, or changes had. h is what the space holds,
// of which the agent picks its provider and MCP servers, and harnesses are
// the installation's.
func agentForm(e *env, space v1.Space, h held, harnesses []string, had, from *v1.Agent) *formScreen {
	a := &agentAnswers{}
	title := "New agent"
	source := from
	if had != nil {
		title, source = "Change "+had.Name, had
	}
	if source != nil {
		a.name, a.description, a.harness, a.provider = source.Name, source.Description, source.Harness, source.Provider
		a.model, a.instructions, a.servers = source.Model, source.Instructions, slices.Clone(source.McpServers)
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
	var providerOptions []huh.Option[string]
	for _, p := range h.providers {
		providerOptions = append(providerOptions, huh.NewOption(p.Name+"  "+mutedStyle.Render(p.URL), p.ID))
	}
	var serverOptions []huh.Option[string]
	for _, s := range h.servers {
		serverOptions = append(serverOptions, huh.NewOption(s.Name, s.ID).Selected(slices.Contains(a.servers, s.ID)))
	}
	return &formScreen{
		name: title,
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
					huh.NewSelect[string]().Title("Model provider").Options(providerOptions...).Value(&a.provider),
				),
				// The provider is chosen in the group before, so it does not
				// change while its models load.
				huh.NewGroup(
					huh.NewSelect[string]().Title("Model").Description("The models that the provider lists. / filters them.").
						OptionsFunc(func() []huh.Option[string] { return modelOptions(e, h.providerIn(a.provider), model) }, &a.provider).
						Value(&a.chosen).Height(12),
				),
				huh.NewGroup(
					huh.NewInput().Title("Model").Description("The provider's name for the model.").Value(&a.model).Validate(required("a model")),
				).WithHideFunc(func() bool { return a.chosen != typed }),
				huh.NewGroup(
					// The height holds the title, the description and the options.
					huh.NewMultiSelect[string]().Title("MCP servers").Description("space or x picks a server.").
						Options(serverOptions...).Value(&a.servers).Height(min(len(serverOptions), 10)+3),
				).WithHideFunc(func() bool { return len(serverOptions) == 0 }),
				huh.NewGroup(
					huh.NewText().Title("Instructions").Description("What the agent gets before every turn. ctrl+j starts a new line.").
						Lines(10).Value(&a.instructions),
				),
			)
		},
		send: func() (string, error) {
			chosen := a.chosen
			if chosen == typed {
				chosen = strings.TrimSpace(a.model)
			}
			agent := v1.Agent{
				Space: space.Name, Name: strings.TrimSpace(a.name), Description: strings.TrimSpace(a.description),
				Harness: a.harness, Provider: a.provider, Model: chosen,
				Instructions: a.instructions, McpServers: a.servers,
			}
			if had == nil {
				_, err := e.api.CreateAgent(e.ctx, agent)
				return "Registered the agent " + agent.Name + ".", err
			}
			agent.Harness = had.Harness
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
