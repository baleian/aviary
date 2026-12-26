---
title: Conversations
description: Talk to an agent in sessions, which keep the conversation and its files, sleep while idle, and end.
---

A conversation with an agent is a **session**, and each message in it is a
**turn**. Over A2A, a session is a context and a turn is a task.

## Talk to an agent

```bash
aviary chat reviewer
```

Each line is a message. The answer streams back with the agent's tool calls,
thoughts and plan. The first message begins a session and prints its ID. To
continue the session later:

```bash
aviary chat reviewer --session 0193a8b0-4f1c-7b22-8e6d-91a3c5f7e2b4
```

To send one message and print the answer, as a script would:

```bash
aviary chat reviewer -m "Summarize the change in two sentences."
```

Ctrl-C stops the agent's turn; between turns, it ends the conversation.
[`aviary tui`](./terminal-ui.md) offers the same in a full-screen view.

## A session

A session runs in a sandbox of its own. The harness keeps the conversation
in the sandbox's home directory, with the files that the agent writes there,
so each turn continues where the last one ended. Sessions share no
sandboxes, files or conversations.

A session runs one turn at a time: a message that comes while a turn runs
waits for it. A turn also waits while you have as many sessions at work as
the installation allows, or while no worker has [room](../operate/capacity.md).
The app shows below the message what it waits for.

## Background work

An agent can leave a command or a subagent running when its turn ends, such
as a development server, and you can go on talking to it. Once that work
ends, the agent can tell you the result without another message from you.

A change of the agent's model, instructions or MCP servers takes effect once
that work has ended, and a message that you send before then waits for it.

You can stop one piece of work while the rest goes on. Ending the session
stops all of it. Over the API, see
[Background work](../reference/api/sessions.md#background-work).

## Sleeping sessions

A session with no running turn or background work is put to sleep after five
minutes by default, or sooner when another session needs its room. A snapshot holds its
sandbox, which then uses no CPU or memory. The next message wakes it, and
the harness continues where it left off.

## Open a shell in the sandbox

```bash
aviary shell 0193a8b0-4f1c-7b22-8e6d-91a3c5f7e2b4
```

The shell runs in the session's sandbox as the agent's user, in
`/home/workspace`. It can change what the agent can, but not the
attachments. Its `/tmp` is its own and goes when the shell ends. It does not
see the agent's processes, and what it leaves running ends with it. It
reaches the network through a proxy that its environment names: tools that
use `HTTPS_PROXY`, such as curl, git, pip and npm, reach what the agent can,
and others, such as ssh, do not. A command after `--` runs in place of the
shell:

```bash
aviary shell 0193a8b0-4f1c-7b22-8e6d-91a3c5f7e2b4 -- ls /home/.attachments
```

A shell wakes a sleeping session and keeps it awake. A shell with no input or
output for as long as an idle session stays awake closes: open it again to
go on. Where callers sign in, only the session owner can open a shell.

## Copy files out of the sandbox

```bash
aviary cp 0193a8b0-4f1c-7b22-8e6d-91a3c5f7e2b4:report ./report
```

`aviary cp` copies a file or a folder as `cp -r` does, from
`/home/workspace` unless the path is absolute. Only files and folders are
copied: links and other special files are skipped and named.

## List and end sessions

```bash
aviary sessions list reviewer
aviary sessions delete 0193a8b0-4f1c-7b22-8e6d-91a3c5f7e2b4
```

Where callers [sign in](../operate/sign-in.md#sessions), the list has the
sessions of everyone in the agent's space, and `--mine` only yours.

Save any workspace files you need before ending a session. Ending it
deletes the sandbox and its files, and stops background work. An installation can also end idle
sessions automatically. See
[When sessions end](../operate/storage.md#when-sessions-end).

What is said in each turn, including the agent's thoughts and tool calls, is
kept with the session after the turn ends. See
[Building on the core](../operate/building-on-the-core.md#conversation-history).
