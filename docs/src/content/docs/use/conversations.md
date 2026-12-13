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
waits for it. Turns also wait for room on a worker: see
[Capacity](../operate/capacity.md).

## Sleeping sessions

A session with no running turn is put to sleep after five minutes by
default, or sooner when another session needs its room. A snapshot holds its
sandbox, which then uses no CPU or memory. The next message wakes it, and
the harness continues where it left off.

## Fork a session

```bash
aviary sessions fork 0193a8b0-4f1c-7b22-8e6d-91a3c5f7e2b4
```

A fork is a new session that goes on from the last turn of another, with
its conversation, the agent's memory and the files in its sandbox. From
then on the two go their own ways: fork a session to try another direction
and keep the first. A session forks while none of its turns runs, and once
it has ended, for as long as its snapshot is kept. See
[Forks](../reference/api/sessions.md#forks) in the API reference.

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
go on. Where callers sign in, only a session's owner and administrators open
shells in it.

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

Ending a session deletes its sandbox. The sandbox's snapshot, with the
agent's memory and the files, is kept for 30 days by default, while the
session can be forked, and then deleted. An installation can also end
sessions that have been idle for too long: see
[When sessions end](../operate/storage.md#when-sessions-end).

What is said in each turn, including the agent's thoughts and tool calls, is
kept with the session after the turn ends. See
[Building on the core](../operate/building-on-the-core.md#conversation-history).
