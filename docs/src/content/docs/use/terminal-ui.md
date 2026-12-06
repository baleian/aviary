---
title: Terminal UI
description: Go through the spaces of an installation, what they hold, and their agents, and talk to the agents, in a terminal UI.
---

`aviary tui` opens a terminal UI over the installation that the
[CLI](../reference/cli.md) reaches, with the same flags: `--server`,
`--token-file` and the kubeconfig's.

```bash
aviary tui
aviary tui --space team-a
```

## Spaces

The first screen says who the API takes you for, and lists the spaces that
you see, with your role in each. A space shows what it holds, its agents,
model providers and MCP servers and its secret store, and opens a view of
each: `a`, `p`, `m` and `s`. `--space` or `$AVIARY_SPACE` opens a space at
once.

A view lists what the space holds, with the details of the one under the
cursor. A value that is kept as a secret is not shown, and a provider's key
in plain text shows its last four characters. Only the space's editors see
its model providers and MCP servers.

The screens of a space follow it as it changes, by any client: what it
holds, the sessions of its agents, and your role and its secret store as its
declaration changes. Where they may have missed a change, as when the
connection breaks, they load again.

The secret store is as the space's declaration sets it: where it is, and
which of its keys the space's providers and MCP servers name. It does not
change here.

## Register and change

In the views of agents, model providers and MCP servers, an editor of the
space registers one with `n`, changes the one under the cursor with `e`,
and deletes it with `d`, then `y`. A form asks one thing after another: `enter`
goes on, `shift+tab` goes back, and `esc` leaves without a change.

- A provider's key is in plain text, kept as a secret, a key of the space's
  secret store, or none, or the provider takes the token of each turn's
  sender.
- The headers of a provider, or of an MCP server at a URL, come after its
  other fields, in a list. `a` adds a header: its name, then whether its
  value is in plain text, a secret that is not shown again, or a key of the
  space's secret store, then the value. `e` changes the header under the
  cursor, whose stored value it may keep, `d` deletes it, and `enter` goes
  on.
- An MCP server is at a URL, with headers, or a command that the harness
  runs in the sandbox, with arguments a line each and an environment as
  `NAME=value` lines.
- An agent's harness is one of the installation's, its model provider and
  its MCP servers are the space's, and its model is one of those that the
  provider lists: the form offers them to choose from, `/` filtering a long
  list, and says of each provider and MCP server what its check found.
  Where the provider's models do not load, the form says why, and the model
  is typed. Its instructions take many lines. Its harness does not change.

Before it saves a model provider, or an MCP server at a URL, the form checks
it: whether it answers, whatever it answers, since some do not list their
models or tools to everyone, and how many it lists if it lists them. One
that answers but lists none comes with a warning, which says why, and what
it said, where it refused to list them. A gateway in front of a server may
list none in place of the server's refusal, and tell why only in its logs.
`enter` then saves it, also when it does not answer, and `esc` goes back to
the form.

In the view of agents, `@` lists the folders and files of the folder in
which `aviary` runs, to pick a file of an agent in YAML or JSON, as
`aviary agents create -f` takes it. Typing narrows the list, `enter` opens
a folder or picks a file, and `backspace` goes up a folder. The form of a
new agent opens with what the file gives, to be sent as it is or changed
first.

## Agents and their sessions

`enter` on an agent opens it: what it is, how many of its sessions go on
and are awake, and its sessions, the newest first. A session shows its
sandbox, `●` awake, `○` asleep or `✕` lost, its title, and the state of
its last turn. Only the sessions that go on are listed: `a` lists those
that ended too. `x`, then `y`, ends the session under the cursor and
deletes its sandbox, and `e` changes the agent.

## Talk to an agent

`n` on an agent begins a session, and `enter` on a session continues it.
The conversation fills the screen: the agent and the session at the top,
with the session's MCP servers, the first three by name and the rest
counted, its sandbox and, once its harness tells it, how full its context
is, its turns, the oldest at the top, and the input at the bottom. The top
follows the session as it changes, by any client: its title, its servers,
and its sandbox as it wakes and sleeps. The first message of a new session
begins it, and titles it until the harness gives it a title of its own.

`enter` sends the message, and `shift+enter` or `ctrl+j` begins a new line.
The agent's turn shows as it runs: what the agent thinks, the tools that it
calls with the first line of their output, its plan, and what it says. A
turn that did not complete says how it ended, and a turn that the agent no
longer remembers says so.

The conversation follows every turn of the session, whoever sends it. A
message sent while another turn runs waits in the queue, below that turn,
until its own turn begins. `esc` cancels your turn that runs, or else your
message that waits in the queue, and otherwise goes back.

When the agent's harness asks for permission, the request takes the place
of the input with its options: `↑` `↓` and `enter`, or the option's
number, send the answer. Anyone in the session may answer.

`/mcp`, sent as a message, lists the space's MCP servers with what their
checks found, the agent's marked and the session's picked: the servers that
you pick are the session's from its next message. The last line picks the
agent's in their place, which `enter` takes. To a member of the space, it names the servers that are
on, which its editors change.

## Keys

| Key | Does |
| --- | --- |
| `↑` `↓`, `enter` | Move, and open. |
| `esc` | Go back to the screen before. In a conversation, cancel your turn first. |
| `n`, `e`, `d` | Register, change, or delete. On an agent, `n` begins a session. |
| `@` | Fill the form of a new agent from a file. |
| `x`, `a` | End a session, and list the sessions that ended too. |
| `enter`, `shift+enter` | Send a message, and begin a new line in it or in a field of many lines. `shift+enter` needs a terminal that tells it from `enter`, as those of the kitty keyboard protocol do; `ctrl+j` begins a new line in every terminal, and the hints say which works. |
| `pgup`, `pgdown` | Scroll a conversation. |
| `r` | Load again. |
| `q`, `ctrl+c` | Quit. In a conversation, only `ctrl+c`. |

A shortcut takes its letter in either case. When the API refuses a request,
the line above the keys says why.
