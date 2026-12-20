---
title: Terminal UI
description: Browse spaces, register agents and talk to them in a terminal UI.
---

`aviary tui` opens a terminal UI over the installation that the
[CLI](../reference/cli.md) reaches, and takes the same flags.

```bash
aviary tui
aviary tui --space team-a
```

![The agents of a space in the terminal UI, with the details of the one under the cursor](../../../assets/screens/terminal-ui.png)

The screens follow changes made by any client, so several people can work in
the same space at once.

## Spaces

The first screen lists the spaces that you see, with your role in each.
`--space` or `$AVIARY_SPACE` opens a space directly. In a space, `a`, `p`,
`m`, `s` and `l` open its agents, model providers, MCP servers, secret store
and all its sessions, the last active first. The secret store screen, for
editors, checks that the store is reached and has the keys that the values name.
An agent's details include its A2A address, at which your applications call
it, and `c` shows a request and a Python program that call it.

`/` filters a list by name.

## Register and change

An editor registers with `n`, changes the item under the cursor with `e`,
and deletes it with `d`. Before it saves a model provider or an MCP server
at a URL, the form checks that the endpoint answers and lists its models or
tools, and warns if it does not.

In the view of agents, `@` fills the form of a new agent from a YAML or
JSON file, as `aviary agents create -f` takes it.

## Talk to an agent

`enter` on an agent lists its sessions. `n` begins a session, and `enter`
on a session continues it. Where you sign in, you can read every session of the
agent, and `m` lists only yours. Only a session's owner and administrators
write in it, answer its requests, cancel its turns, retitle it and end it:
for others the conversation is read-only.

`enter` sends a message, and `shift+enter` or `ctrl+j` begins a new line.
The conversation shows every turn of the session, whoever sends it. A
message sent while a turn runs waits for it. `ctrl+x` cancels your running
turn or waiting message, and for an administrator, with no turn of their own,
another person's running turn. `esc` leaves the conversation, and the turn
goes on.

When a turn shows a preview, press `ctrl+r` to open its details. Use `tab`
to choose a field or the next page of items. Press `enter` to read or
continue, and `esc` to return to the conversation.

Type `@` to mention a file by its path from the folder where `aviary` runs:
`tab` opens a folder and takes a file. The message carries each file that
it mentions right where it mentions it. A small picture or PDF is in the
message itself, and any other file is uploaded and waits for the agent in
its sandbox, under `/home/.attachments/`.

When the harness asks for permission, pick an option with `↑` `↓` and
`enter`, or type its number. The request
shows the command or file the call is about and a preview of the changes it
makes. A tool call that changes files lists each file with the lines added and
removed, and `ctrl+o` shows the changes.

In a conversation:

- `/mcp` picks the MCP servers that the session uses from its next message,
  for administrators and for the owner if an editor of the space.
- `/shell` opens a [shell](./conversations.md#open-a-shell-in-the-sandbox)
  in the session's sandbox, in place of the conversation until it exits.
- `/usage` shows the session's token usage.
- `/fork` [forks](./conversations.md#fork-a-session) the session and opens
  the fork.
- `/help` lists the keys of a conversation.

## Keys

| Key | Does |
| --- | --- |
| `↑` `↓`, `enter` | Move, and open. |
| `esc` | Go back. In a conversation, the turn goes on. |
| `ctrl+x` | In a conversation, cancel your turn. |
| `?` | List the keys of the screen. |
| `/` | Filter a list by name. `enter` opens the row, `esc` clears the filter. |
| `n`, `e`, `d` | Register, change, or delete. On an agent, `n` begins a session. |
| `x`, `a` | End the session under the cursor, and show ended sessions too. |
| `f` | Fork the session under the cursor, and open the fork. |
| `m` | On an agent or the space's sessions, list only your sessions, or everyone's. |
| `o` | On an agent, order its sessions by last activity or by when they began. |
| `pgup`, `pgdown` | Scroll a conversation, as the mouse wheel does. Hold shift to select text. |
| `r` | Reload. |
| `q`, `ctrl+c` | Quit. In a conversation, only `ctrl+c`. |
