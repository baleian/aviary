---
title: CLI
description: The aviary command, which registers agents and talks to them.
---

`aviary` registers the model providers, MCP servers and agents of an
installation, lists and ends their sessions, and talks to the agents.
`make cli` builds it for your machine as `.out/aviary`. Copied onto the
`PATH` as `kubectl-aviary`, it is also `kubectl aviary`.

## Reaching the API

The command reaches the API at `--server`, or at `AVIARY_SERVER`, such as
`https://aviary.example.com`. Without either, it forwards a local port to a
Supervisor of the cluster that the kubeconfig names, as
`kubectl port-forward` does: `--kubeconfig`, `--context` and `--namespace`
(`-n`, `aviary-system` by default) say where.

Where callers [sign in](../operate/sign-in.md#the-aviary-command), the
command sends the token in the file at `--token-file`, or at
`AVIARY_TOKEN_FILE`, or else in `~/.config/aviary/token` if it exists.
`aviary login` writes the file, with a refresh token next to it, with which
the command renews the token before it expires and when the API refuses it.
The command reads the file for each request, so that a tool that renews the
token can rewrite it.

## Naming things

Commands take an agent, a model provider or an MCP server by its ID, by the
beginning of its ID, or by its name, as long as these name only one. A
session is taken by its ID.

## Spaces

`--space`, or `AVIARY_SPACE`, names the space that commands work in: they
create in it, list only what is in it, and find names in it. Without
either, they create in the space `default`, and list and find in every
space.

## Output

`--output` (`-o`) is `table`, the default, `json` or `yaml`. JSON and YAML
show the API's fields.

## Commands

| Command | Does |
| --- | --- |
| `aviary harnesses list` | Lists the harnesses that agents can use. |
| `aviary spaces list` | Lists the spaces that you see, with your role in each. |
| `aviary providers list`, `get`, `create`, `update`, `delete` | Registers [model providers](../use/model-providers.md). |
| `aviary mcp list`, `get`, `create`, `update`, `delete` | Registers [MCP servers](../use/mcp-servers.md). |
| `aviary agents list`, `get`, `create`, `update`, `delete` | Registers [agents](../use/agents.md). |
| `aviary sessions list [<agent>]`, `get <session>`, `update <session>`, `delete <session>` | Lists an agent's sessions, or without one those of the agents of the space that `--space` names, newest first, shows one, titles one, or ends one. `list` takes `--limit`, `--before`, `--mine`, for only the sessions that you opened, and `--order active`, for those that were active last first. `update` takes `--title`. |
| `aviary sessions read <session> <seq>` | Prints the turn as JSON. To continue, pass `--after <next_item> --revision <revision>`. To write a [long value](./api/sessions.md#long-values) to standard output, use `--item <item> --at <at>` from `excerpts`. Resume with `--offset <bytes> --revision <revision>`. Add `--decode` for the bytes of a picture or another file, and redirect them to one. |
| `aviary chat <agent>` | Talks to an agent: see [Conversations](../use/conversations.md). |
| `aviary shell <session> [-- <command>…]` | Opens a shell in the session's sandbox, or runs the command there, and exits with its exit code: see [Open a shell in the sandbox](../use/conversations.md#open-a-shell-in-the-sandbox). |
| `aviary cp <session>:<path> <local>` | Copies a file or a folder out of the session's sandbox: see [Copy files out of the sandbox](../use/conversations.md#copy-files-out-of-the-sandbox). |
| `aviary tui` | Opens a [terminal UI](../use/terminal-ui.md) over the installation. |
| `aviary login` | Signs you in to the installation's identity provider and writes the token file. |
| `aviary logout` | Deletes the token file and its refresh token. |
| `aviary whoami` | Shows who the API takes you for, with your name, whether you are an administrator, and your roles in spaces. |

`create` and `update` take a file of the resource's fields, in YAML or JSON,
with `-f`, or `-` for the standard input. Without `-f`, `update` changes only
what its flags give, and fails if someone else changes the resource
meanwhile. A file with `updated_at`, as `get -o yaml` writes it, replaces the
resource only if it has not changed since then.

| Flags of `providers create` and `update` | |
| --- | --- |
| `--name`, `--url` | The provider's name and base URL. |
| `--api-key-file FILE` | The key, read from the file, as a secret. |
| `--header NAME=VALUE` | A header, with its value in plain text. Repeatable. |
| `--header-file NAME=FILE` | A header, with its value read from the file, as a secret. Repeatable. |
| `--api-key-ref KEY`, `--header-ref NAME=KEY` | The key, or a header, with its value under the key in the space's secret store. `--header-ref` is repeatable. |
| `--user-token` | The requests carry the token of the turn's sender in place of a key. |

| Flags of `mcp create` and `update` | |
| --- | --- |
| `--name` | The server's name. |
| `--url` | The URL of a server over Streamable HTTP. |
| `--header NAME=VALUE`, `--header-file NAME=FILE`, `--header-ref NAME=KEY` | A header of a server at a URL, with its value in plain text, read from the file as a secret, or under the key in the space's secret store. Repeatable. |
| `--user-token` | The requests of a server at a URL carry the token of the turn's sender. |
| `--command`, `--arg`, `--env NAME=VALUE` | The command of a server over stdio, its arguments and its environment. `--arg` and `--env` are repeatable, and replace all of them. |

| Flags of `agents create` and `update` | |
| --- | --- |
| `--name`, `--description` | The agent's name, and what it does. |
| `--harness` | One of the installation's harnesses. It does not change. |
| `--provider`, `--model` | The model: a provider, and the provider's name for the model. |
| `--instructions`, `--instructions-file` | The agent's instructions, or a file of them. |
| `--mcp` | An MCP server that the agent uses. Repeatable, and replaces all of them. |
| `--a2ui` | Lets the agent draw [surfaces](./api/a2a.md#surfaces) for clients that show them; `--a2ui=false` stops it. |

| Flags of `chat` | |
| --- | --- |
| `--session` | Continue the session with this ID, after showing its latest turns. |
| `--history` | How many of the session's latest turns to show when continuing it: 10 by default, and 0 for none. |
| `-m`, `--message` | Send just this message, and write the answer to the standard output. |

Keys and header values are read from files rather than taken as flags, so
that they stay out of the shell's history.
