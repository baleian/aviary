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

Each line is a message. The agent's answer streams back, with a line for
each tool that it calls, its thoughts and its plan. The first message begins
a session, whose ID the command shows. To continue the session later:

```bash
aviary chat reviewer --session 0193a8b0-4f1c-7b22-8e6d-91a3c5f7e2b4
```

To send one message and print the answer, as a script would:

```bash
aviary chat reviewer -m "Summarize the change in two sentences."
```

Ctrl-C stops the agent's turn; between turns, it ends the conversation.

## A session

A session runs in a sandbox of its own, which runs the agent's harness. The
harness keeps the conversation in the sandbox's home directory, with the
files that the agent writes there, so each turn continues where the last
one ended. Sessions do not share sandboxes, files or conversations.

A session runs one turn at a time. A message that comes while a turn runs
waits for it, and the session's turns run in the order in which their
messages came. Turns also wait in a queue for room on a worker, in the order
they were sent; a turn that waits there too long expires.

## Sleeping sessions

A session with no running turn is put to sleep after a while, five minutes
by default: a snapshot holds its sandbox, which leaves its worker and uses
no CPU or memory. The next message wakes it, and the harness continues where
it left off. A session also sleeps when another session needs its room.

## Sessions of an agent

```bash
aviary sessions list reviewer
```

Each session shows its title, which its harness gives it, its sandbox's
state, and the state of its last turn. A session that was not used for
longer than the installation keeps sandboxes ends by itself; the default
keeps them until the session is ended.

## End a session

```bash
aviary sessions delete 0193a8b0-4f1c-7b22-8e6d-91a3c5f7e2b4
```

Ending a session deletes its sandbox with its files and snapshot, which
cannot be recovered. An ended session takes no message.

## What is kept of a turn

What is said in a turn, the answer and the tools that the agent called, is
kept for an hour after the turn ends, for clients that follow or read it.
After that, the turn shows only how it ran. Aviary keeps no history of
conversations: the agent remembers its session, and an application that
shows conversations records them as they stream. See
[Building on the core](../operate/building-on-the-core.md).
