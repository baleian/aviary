---
title: Terminal UI
description: Go through the spaces of an installation, what they hold, and their agents in a terminal UI.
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
- Headers are one a line, as `name: value`. `(secret) value` keeps the
  value as a secret, `(store) key` names a key of the space's secret store,
  and `(stored)` keeps a value that is stored already.
- An MCP server is at a URL, with headers, or a command that the harness
  runs in the sandbox, with arguments a line each and an environment as
  `NAME=value` lines.
- An agent's harness is one of the installation's, its model is a
  provider's of the space, and its MCP servers are the space's: the form
  offers them to choose from. Its instructions take many lines. Its harness
  does not change.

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

`enter` on a session shows its conversation, the oldest turn at the top:
each message with its sender, what the agent thought, the tools that it
called with the first line of their output, its plan, the approval
requests of its harness and their answers, and what it said. A turn that
did not complete says how it ended, and a turn that the agent no longer
remembers says so.

## Keys

| Key | Does |
| --- | --- |
| `↑` `↓`, `enter` | Move, and open. |
| `esc` | Go back to the screen before. |
| `n`, `e`, `d` | Register, change, or delete. |
| `@` | Fill the form of a new agent from a file. |
| `x`, `a` | End a session, and list the sessions that ended too. |
| `pgup`, `pgdown` | Scroll a conversation. |
| `ctrl+j` | A new line, in a field of many lines. |
| `r` | Load again. |
| `q`, `ctrl+c` | Quit. |

When the API refuses a request, the line above the keys says why.
