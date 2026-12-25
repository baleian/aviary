package cmd

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	v1 "aviary/api/v1"
	"aviary/cli/internal/client"
)

func harnessesCommand(o *options) *cobra.Command {
	command := &cobra.Command{Use: "harnesses", Short: "List the harnesses that agents can use"}
	command.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List the harnesses",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				harnesses, err := api.Harnesses(ctx)
				if err != nil {
					return err
				}
				var rows [][]string
				for _, harness := range harnesses {
					rows = append(rows, []string{harness.Name})
				}
				return o.show(command.OutOrStdout(), v1.Harnesses{Harnesses: harnesses}, []string{"NAME"}, rows)
			})
		},
	})
	return command
}

// values are the flags that give an endpoint's key and headers: headers in
// plain text as NAME=VALUE, the key and headers whose values are secrets from
// files, which the installation stores encrypted, and those whose values are
// in the space's secret store, by their keys.
type values struct {
	key, keyRef          string
	plain, secrets, refs []string
	userToken            bool
}

func (v *values) flags(command *cobra.Command, key bool) {
	if key {
		command.Flags().StringVar(&v.key, "api-key-file", "", "file with the endpoint's key, a secret, or - for the standard input")
		command.Flags().StringVar(&v.keyRef, "api-key-ref", "", "the key in the space's secret store whose value is the endpoint's key")
	}
	command.Flags().StringArrayVar(&v.refs, "header-ref", nil, "a header of every request to the endpoint, as NAME=KEY with its value under KEY in the space's secret store; repeatable")
	command.Flags().BoolVar(&v.userToken, "user-token", false, "authorize the requests with the token of the turn's sender, where callers sign in")
	command.Flags().StringArrayVar(&v.plain, "header", nil, "a header of every request to the endpoint, as NAME=VALUE in plain text; repeatable")
	command.Flags().StringArrayVar(&v.secrets, "header-file", nil, "a header of every request to the endpoint, as NAME=FILE with a secret value in the file; repeatable")
}

// apply sets the headers from the flags in headers, and returns them.
func (v *values) apply(headers []v1.Header) ([]v1.Header, error) {
	var given []v1.Header
	for _, flag := range v.plain {
		name, value, found := strings.Cut(flag, "=")
		if !found || name == "" || value == "" {
			return nil, fmt.Errorf("--header %q is not NAME=VALUE", flag)
		}
		given = append(given, v1.Header{Name: strings.ToLower(name), Credential: v1.Credential{Value: value}})
	}
	for _, flag := range v.secrets {
		name, path, found := strings.Cut(flag, "=")
		if !found || name == "" || path == "" {
			return nil, fmt.Errorf("--header-file %q is not NAME=FILE", flag)
		}
		value, err := readFile(path)
		if err != nil {
			return nil, err
		}
		secret := &v1.Secret{Value: strings.TrimSpace(string(value))}
		given = append(given, v1.Header{Name: strings.ToLower(name), Credential: v1.Credential{Secret: secret}})
	}
	for _, flag := range v.refs {
		name, key, found := strings.Cut(flag, "=")
		if !found || name == "" || key == "" {
			return nil, fmt.Errorf("--header-ref %q is not NAME=KEY", flag)
		}
		given = append(given, v1.Header{Name: strings.ToLower(name), Credential: v1.Credential{Secret: &v1.Secret{Key: key}}})
	}
	for _, header := range given {
		replaced := false
		for i := range headers {
			if headers[i].Name == header.Name {
				headers[i], replaced = header, true
			}
		}
		if !replaced {
			headers = append(headers, header)
		}
	}
	return headers, nil
}

// keyOf returns the key from the flag's file, as a secret, or named in the
// space's secret store, or nil if neither flag is set.
func (v *values) keyOf() (*v1.Credential, error) {
	switch {
	case v.key != "" && v.keyRef != "":
		return nil, errors.New("--api-key-file and --api-key-ref give the key both")
	case v.keyRef != "":
		return &v1.Credential{Secret: &v1.Secret{Key: v.keyRef}}, nil
	case v.key == "":
		return nil, nil
	}
	value, err := readFile(v.key)
	if err != nil {
		return nil, err
	}
	return &v1.Credential{Secret: &v1.Secret{Value: strings.TrimSpace(string(value))}}, nil
}

// auth returns the auth of an endpoint whose requests carry the token of the
// turn's sender, if the flag says so, or else their key and headers.
func (v *values) auth() string {
	if v.userToken {
		return v1.AuthUserToken
	}
	return ""
}

// kindOf names how a value is kept, as a table shows it: a secret, by its key
// in the secret store, in plain text, or none.
func kindOf(value *v1.Credential) string {
	switch {
	case value == nil:
		return "-"
	case value.Secret != nil && value.Secret.Key != "":
		return "store:" + value.Secret.Key
	case value.Secret != nil:
		return "secret"
	}
	return "plain"
}

// findProvider returns the ID of the provider that ref names in the space,
// or in any space if space is empty.
func findProvider(ctx context.Context, api *client.Client, space, ref string) (string, error) {
	providers, err := api.Providers(ctx, space)
	if err != nil {
		return "", err
	}
	return client.Find(providers, ref, "model provider",
		func(p v1.Provider) string { return p.ID }, func(p v1.Provider) string { return p.Name })
}

// findServer returns the ID of the MCP server that ref names, as
// findProvider does.
func findServer(ctx context.Context, api *client.Client, space, ref string) (string, error) {
	servers, err := api.McpServers(ctx, space)
	if err != nil {
		return "", err
	}
	return client.Find(servers, ref, "MCP server",
		func(s v1.McpServer) string { return s.ID }, func(s v1.McpServer) string { return s.Name })
}

// findAgent returns the ID of the agent that ref names, as findProvider
// does.
func findAgent(ctx context.Context, api *client.Client, space, ref string) (string, error) {
	agents, err := api.Agents(ctx, space)
	if err != nil {
		return "", err
	}
	return client.Find(agents, ref, "agent",
		func(a v1.Agent) string { return a.ID }, func(a v1.Agent) string { return a.Name })
}

// headerNames names the headers of an endpoint, as a table shows them, with
// the authorization header that carries the user's token if the auth says so.
func headerNames(headers []v1.Header, auth string) string {
	var names []string
	if auth == v1.AuthUserToken {
		names = append(names, "authorization (user token)")
	}
	for _, header := range headers {
		names = append(names, header.Name)
	}
	return orNone(strings.Join(names, ","))
}

func providersCommand(o *options) *cobra.Command {
	command := &cobra.Command{Use: "providers", Short: "Register the model providers of agents"}
	show := func(command *cobra.Command, value any, providers ...v1.Provider) error {
		var rows [][]string
		for _, p := range providers {
			key := kindOf(p.APIKey)
			if p.Auth == v1.AuthUserToken {
				key = "user token"
			}
			rows = append(rows, []string{p.ID, p.Space, p.Name, p.URL, key, headerNames(p.Headers, "")})
		}
		return o.show(command.OutOrStdout(), value, []string{"ID", "SPACE", "NAME", "URL", "KEY", "HEADERS"}, rows)
	}
	command.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List the model providers",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				providers, err := api.Providers(ctx, o.spaceName())
				if err != nil {
					return err
				}
				return show(command, v1.Providers{Providers: providers}, providers...)
			})
		},
	}, &cobra.Command{
		Use:   "get PROVIDER",
		Short: "Show a model provider",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				id, err := findProvider(ctx, api, o.spaceName(), args[0])
				if err != nil {
					return err
				}
				provider, err := api.Provider(ctx, id)
				if err != nil {
					return err
				}
				return show(command, provider, provider)
			})
		},
	}, &cobra.Command{
		Use:   "delete PROVIDER",
		Short: "Delete a model provider that no agent uses",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				id, err := findProvider(ctx, api, o.spaceName(), args[0])
				if err != nil {
					return err
				}
				if err := api.DeleteProvider(ctx, id); err != nil {
					return err
				}
				fmt.Fprintln(command.OutOrStdout(), "deleted", id)
				return nil
			})
		},
	})
	for _, replace := range []bool{false, true} {
		var file, name, url string
		var given values
		edit := &cobra.Command{
			Use:   "create (-f FILE | --name NAME --url URL [--api-key-file FILE | --user-token] [--header NAME=VALUE]... [--header-file NAME=FILE]...)",
			Short: "Register a model provider",
			Long: `Register a model provider: a model endpoint, such as https://api.openai.com/v1,
and what every request to it carries, which the egress gateway puts into the
sandboxes' requests. The key, and the values of --header-file, are secrets
read from files, which the installation stores encrypted and never shows.
The values of --header are in plain text, and shown. With -f, the key can be
in plain text too. With --user-token, the requests carry the token of the
turn's sender in place of a key, where callers sign in and the installation
sends the users' tokens to the URL's host.`,
			Args: cobra.NoArgs,
		}
		if replace {
			edit.Use = "update PROVIDER (-f FILE | [--name NAME] [--url URL] [--api-key-file FILE] [--header NAME=VALUE]... [--header-file NAME=FILE]...)"
			edit.Short = "Change a model provider"
			edit.Long = `Change a model provider. Without -f, what no flag changes stays: also the
secrets, while the URL stays the same.`
			edit.Args = cobra.ExactArgs(1)
		}
		edit.RunE = func(command *cobra.Command, args []string) error {
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				var provider v1.Provider
				var id string
				if replace {
					var err error
					if id, err = findProvider(ctx, api, o.spaceName(), args[0]); err != nil {
						return err
					}
					if file == "" {
						if provider, err = api.Provider(ctx, id); err != nil {
							return err
						}
					}
				}
				if file != "" {
					if err := decodeFile(file, &provider); err != nil {
						return err
					}
				}
				if command.Flags().Changed("name") {
					provider.Name = name
				}
				if command.Flags().Changed("url") {
					provider.URL = url
				}
				if command.Flags().Changed("user-token") {
					provider.Auth = given.auth()
				}
				var err error
				if provider.Headers, err = given.apply(provider.Headers); err != nil {
					return err
				}
				if key, err := given.keyOf(); err != nil {
					return err
				} else if key != nil {
					provider.APIKey = key
				}
				if replace {
					provider, err = api.ReplaceProvider(ctx, id, provider)
				} else {
					if provider.Space == "" {
						provider.Space = o.spaceName()
					}
					provider, err = api.CreateProvider(ctx, provider)
				}
				if err != nil {
					return err
				}
				return show(command, provider, provider)
			})
		}
		edit.Flags().StringVarP(&file, "filename", "f", "", "file with the provider in YAML or JSON, or - for the standard input")
		edit.Flags().StringVar(&name, "name", "", "the provider's name")
		edit.Flags().StringVar(&url, "url", "", "the base URL of the model endpoint")
		given.flags(edit, true)
		command.AddCommand(edit)
	}
	return command
}

func mcpCommand(o *options) *cobra.Command {
	command := &cobra.Command{Use: "mcp", Short: "Register the MCP servers of agents"}
	show := func(command *cobra.Command, value any, servers ...v1.McpServer) error {
		var rows [][]string
		for _, s := range servers {
			target := s.URL
			if s.Transport == v1.TransportStdio {
				target = strings.Join(append([]string{s.Command}, s.Args...), " ")
			}
			rows = append(rows, []string{s.ID, s.Space, s.Name, s.Transport, target, headerNames(s.Headers, s.Auth)})
		}
		return o.show(command.OutOrStdout(), value, []string{"ID", "SPACE", "NAME", "TRANSPORT", "TARGET", "HEADERS"}, rows)
	}
	command.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List the MCP servers",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				servers, err := api.McpServers(ctx, o.spaceName())
				if err != nil {
					return err
				}
				return show(command, v1.McpServers{McpServers: servers}, servers...)
			})
		},
	}, &cobra.Command{
		Use:   "get SERVER",
		Short: "Show an MCP server",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				id, err := findServer(ctx, api, o.spaceName(), args[0])
				if err != nil {
					return err
				}
				server, err := api.McpServer(ctx, id)
				if err != nil {
					return err
				}
				return show(command, server, server)
			})
		},
	}, &cobra.Command{
		Use:   "delete SERVER",
		Short: "Delete an MCP server, which the agents that use it go on without",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				id, err := findServer(ctx, api, o.spaceName(), args[0])
				if err != nil {
					return err
				}
				if err := api.DeleteMcpServer(ctx, id); err != nil {
					return err
				}
				fmt.Fprintln(command.OutOrStdout(), "deleted", id)
				return nil
			})
		},
	})
	for _, replace := range []bool{false, true} {
		var file, name, url, run string
		var arguments, environment []string
		var given values
		edit := &cobra.Command{
			Use:   "create (-f FILE | --name NAME (--url URL [--header NAME=VALUE]... [--header-file NAME=FILE]... [--user-token] | --command COMMAND [--arg ARG]... [--env NAME=VALUE]...))",
			Short: "Register an MCP server",
			Long: `Register an MCP server: one at a URL, over Streamable HTTP, whose headers the
egress gateway puts into the sandboxes' requests, with the values of
--header-file as secrets that the installation stores encrypted and never
shows, and with --user-token the token of the turn's sender; or a command
that the harness runs in the sandbox over stdio, such as
npx -y @modelcontextprotocol/server-filesystem. A command's environment
reaches the sandbox as it is: keep secrets out of it.`,
			Args: cobra.NoArgs,
		}
		if replace {
			edit.Use = "update SERVER (-f FILE | [--name NAME] [--url URL] [--header NAME=VALUE]... [--header-file NAME=FILE]... [--command COMMAND] [--arg ARG]... [--env NAME=VALUE]...)"
			edit.Short = "Change an MCP server"
			edit.Long = `Change an MCP server. Without -f, what no flag changes stays: also the
secrets, while the URL stays the same. --arg and --env replace all the
arguments and all the environment.`
			edit.Args = cobra.ExactArgs(1)
		}
		edit.RunE = func(command *cobra.Command, args []string) error {
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				var server v1.McpServer
				var id string
				if replace {
					var err error
					if id, err = findServer(ctx, api, o.spaceName(), args[0]); err != nil {
						return err
					}
					if file == "" {
						if server, err = api.McpServer(ctx, id); err != nil {
							return err
						}
					}
				}
				if file != "" {
					if err := decodeFile(file, &server); err != nil {
						return err
					}
				}
				flags := command.Flags()
				if flags.Changed("name") {
					server.Name = name
				}
				if flags.Changed("url") {
					server.Transport, server.URL, server.Command, server.Args, server.Env = v1.TransportHTTP, url, "", nil, nil
				}
				if flags.Changed("command") {
					server.Transport, server.Command, server.URL, server.Headers, server.Auth = v1.TransportStdio, run, "", nil, ""
				}
				if flags.Changed("user-token") {
					server.Auth = given.auth()
				}
				if flags.Changed("arg") {
					server.Args = arguments
				}
				if flags.Changed("env") {
					server.Env = map[string]string{}
					for _, variable := range environment {
						name, value, found := strings.Cut(variable, "=")
						if !found {
							return fmt.Errorf("--env %q is not NAME=VALUE", variable)
						}
						server.Env[name] = value
					}
				}
				var err error
				if server.Headers, err = given.apply(server.Headers); err != nil {
					return err
				}
				if replace {
					server, err = api.ReplaceMcpServer(ctx, id, server)
				} else {
					if server.Space == "" {
						server.Space = o.spaceName()
					}
					server, err = api.CreateMcpServer(ctx, server)
				}
				if err != nil {
					return err
				}
				return show(command, server, server)
			})
		}
		edit.Flags().StringVarP(&file, "filename", "f", "", "file with the server in YAML or JSON, or - for the standard input")
		edit.Flags().StringVar(&name, "name", "", "the server's name, from which the harness names its tools")
		edit.Flags().StringVar(&url, "url", "", "the server's URL, for a server over Streamable HTTP")
		edit.Flags().StringVar(&run, "command", "", "the server's command, for a server over stdio")
		edit.Flags().StringArrayVar(&arguments, "arg", nil, "an argument of the command; repeatable")
		edit.Flags().StringArrayVar(&environment, "env", nil, "an environment variable of the command, as NAME=VALUE; repeatable")
		given.flags(edit, false)
		command.AddCommand(edit)
	}
	return command
}

func agentsCommand(o *options) *cobra.Command {
	command := &cobra.Command{Use: "agents", Short: "Register agents"}
	show := func(command *cobra.Command, value any, agents ...v1.Agent) error {
		var rows [][]string
		for _, a := range agents {
			rows = append(rows, []string{a.ID, a.Space, a.Name, a.Harness, a.Model, a.Provider, orNone(strings.Join(a.McpServerNames, ","))})
		}
		return o.show(command.OutOrStdout(), value, []string{"ID", "SPACE", "NAME", "HARNESS", "MODEL", "PROVIDER", "MCP SERVERS"}, rows)
	}
	command.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List the agents",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				agents, err := api.Agents(ctx, o.spaceName())
				if err != nil {
					return err
				}
				return show(command, v1.Agents{Agents: agents}, agents...)
			})
		},
	}, &cobra.Command{
		Use:   "get AGENT",
		Short: "Show an agent",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				id, err := findAgent(ctx, api, o.spaceName(), args[0])
				if err != nil {
					return err
				}
				agent, err := api.Agent(ctx, id)
				if err != nil {
					return err
				}
				return show(command, agent, agent)
			})
		},
	}, &cobra.Command{
		Use:   "delete AGENT",
		Short: "Delete an agent, which ends its sessions and deletes their sandboxes",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				id, err := findAgent(ctx, api, o.spaceName(), args[0])
				if err != nil {
					return err
				}
				if err := api.DeleteAgent(ctx, id); err != nil {
					return err
				}
				fmt.Fprintln(command.OutOrStdout(), "deleted", id)
				return nil
			})
		},
	})
	for _, replace := range []bool{false, true} {
		var file, name, description, harness, instructions, instructionsFile, provider, model string
		var servers, examples []string
		var a2ui bool
		edit := &cobra.Command{
			Use:   "create (-f FILE | --name NAME --harness HARNESS --provider PROVIDER --model MODEL [flags])",
			Short: "Register an agent",
			Long: `Register an agent: a harness with a model of a provider, instructions, and MCP
servers. Talk to it with aviary chat, or over A2A at /a2a/agents/<ID>.`,
			Args: cobra.NoArgs,
		}
		if replace {
			edit.Use = "update AGENT (-f FILE | [flags])"
			edit.Short = "Change an agent"
			edit.Long = `Change an agent. Its harness does not change. Without -f, what no flag
changes stays. --mcp replaces all of the agent's MCP servers, and --example all
of its examples.`
			edit.Args = cobra.ExactArgs(1)
		}
		edit.RunE = func(command *cobra.Command, args []string) error {
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				var agent v1.Agent
				var id string
				if replace {
					var err error
					if id, err = findAgent(ctx, api, o.spaceName(), args[0]); err != nil {
						return err
					}
					if file == "" {
						if agent, err = api.Agent(ctx, id); err != nil {
							return err
						}
					}
				}
				if file != "" {
					if err := decodeFile(file, &agent); err != nil {
						return err
					}
				}
				flags := command.Flags()
				set := func(flag string, field *string, value string) {
					if flags.Changed(flag) {
						*field = value
					}
				}
				set("name", &agent.Name, name)
				set("description", &agent.Description, description)
				set("harness", &agent.Harness, harness)
				set("instructions", &agent.Instructions, instructions)
				set("provider", &agent.Provider, provider)
				set("model", &agent.Model, model)
				if flags.Changed("a2ui") {
					agent.A2UI = a2ui
				}
				if instructionsFile != "" {
					content, err := readFile(instructionsFile)
					if err != nil {
						return err
					}
					agent.Instructions = string(content)
				}
				// An empty value leaves none.
				given := func(flag string, field *[]string, values []string) {
					if flags.Changed(flag) {
						*field = slices.DeleteFunc(slices.Clone(values), func(value string) bool { return value == "" })
					}
				}
				given("mcp", &agent.McpServers, servers)
				given("example", &agent.Examples, examples)
				// The API takes IDs, of which the flags and the file may give
				// the beginnings or the names.
				var err error
				if agent.Provider != "" {
					if agent.Provider, err = findProvider(ctx, api, o.spaceName(), agent.Provider); err != nil {
						return err
					}
				}
				for i, server := range agent.McpServers {
					if agent.McpServers[i], err = findServer(ctx, api, o.spaceName(), server); err != nil {
						return err
					}
				}
				if replace {
					agent, err = api.ReplaceAgent(ctx, id, agent)
				} else {
					if agent.Space == "" {
						agent.Space = o.spaceName()
					}
					agent, err = api.CreateAgent(ctx, agent)
				}
				if err != nil {
					return err
				}
				return show(command, agent, agent)
			})
		}
		flags := edit.Flags()
		flags.StringVarP(&file, "filename", "f", "", "file with the agent in YAML or JSON, or - for the standard input")
		flags.StringVar(&name, "name", "", "the agent's name")
		flags.StringVar(&description, "description", "", "what the agent does, for its A2A card")
		flags.StringVar(&harness, "harness", "", "the harness that the agent runs in, as aviary harnesses list names it")
		flags.StringVar(&instructions, "instructions", "", "instructions that the agent gets before every turn")
		flags.StringVar(&instructionsFile, "instructions-file", "", "file with the agent's instructions, or - for the standard input")
		flags.StringVar(&provider, "provider", "", "the model provider of the agent's model")
		flags.StringVar(&model, "model", "", "the provider's name for the agent's model")
		flags.StringArrayVar(&servers, "mcp", nil, "an MCP server that the agent uses; repeatable")
		flags.StringArrayVar(&examples, "example", nil, "a message with which a person may begin, for clients to offer; repeatable")
		flags.BoolVar(&a2ui, "a2ui", false, "let the agent draw A2UI surfaces, such as charts and forms, for clients that show them")
		edit.MarkFlagsMutuallyExclusive("instructions", "instructions-file")
		command.AddCommand(edit)
	}
	return command
}

func spacesCommand(o *options) *cobra.Command {
	command := &cobra.Command{Use: "spaces", Short: "List the spaces that the installation declares"}
	command.AddCommand(&cobra.Command{
		Use:   "list",
		Short: "List the spaces",
		Long: `List the spaces that you see. Where callers sign in, these are the spaces
in which you have a role, whose ROLE is editor or member, and every space
for an administrator.`,
		Args: cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			return o.run(command, func(ctx context.Context, api *client.Client) error {
				spaces, err := api.Spaces(ctx)
				if err != nil {
					return err
				}
				var rows [][]string
				for _, space := range spaces {
					store := "-"
					if provider := space.SecretProvider; provider != nil && provider.Vault != nil {
						store = provider.Vault.Address + " " + provider.Vault.Mount + "/" + provider.Vault.Path
					}
					rows = append(rows, []string{space.Name, orNone(space.Role), store, space.CreatedAt.Local().Format(time.DateTime)})
				}
				return o.show(command.OutOrStdout(), v1.Spaces{Spaces: spaces}, []string{"NAME", "ROLE", "SECRET STORE", "CREATED"}, rows)
			})
		},
	})
	return command
}
