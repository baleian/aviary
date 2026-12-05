---
title: How it works
description: The parts of Aviary, and the path of a message from a client to its session's sandbox and back.
---

Clients call the **Supervisor**: they register model providers, MCP
servers and agents under `/v1`, and talk to the agents over A2A. The
Supervisor has [Agent Substrate](https://github.com/agent-substrate/substrate)
run a **sandbox** for each session on one of the installation's **workers**:
an actor that runs the agent's harness in gVisor, with its own home
directory. The Supervisor hands the session's turns to the **runner** in the
sandbox, which drives the **harness** over the
[Agent Client Protocol](https://agentclientprotocol.com).

The Supervisor keeps the agents, the sessions and how their turns run in
**PostgreSQL**, and what is said in running turns in an **event log**,
Valkey or Redis, which every Supervisor reads. Substrate keeps the snapshots
of sleeping sandboxes in an **object storage**, so a session can wake on any
worker that has room.

A sandbox reaches the outside only through Substrate's **egress gateway**,
and only the hosts that the installation and its turn allow. For each
connection and request, the gateway asks a Supervisor whom it is for, and
logs the answer. It also gets the key of the turn's model provider and the
header values of its MCP servers from a Supervisor, and puts them into the
requests. The Supervisor runs as many replicas as the installation sets, and
any replica serves any request.

## The path of a turn

1. A client sends an agent a message over A2A. A message without a context
   begins a session; one with a context continues that session.
2. The **Supervisor** records the message as the session's next turn and
   queues it, and keeps the message's text in the event log. A Supervisor
   has Substrate create the session's sandbox from the template of the
   agent's harness, or wake it if it sleeps, on a worker that has room, and
   the turn leaves the queue. Queued turns run in the order they were sent;
   [Capacity](../operate/capacity.md) describes what happens when no worker
   has room.
3. The Supervisor follows the turn until it ends, and hands it to the
   runner: the message, the agent's instructions, its model and its MCP
   servers. The runner starts the harness on the first turn, and resumes
   the harness's session on later ones.
4. The harness works on the message in its home directory, `/home`. It
   reaches the agent's model provider and MCP servers at their URLs through
   the [egress gateway](../operate/egress.md), which replaces the
   placeholders that the harness sends with the key and the header values.
   An MCP server over stdio runs in the sandbox itself.
5. The runner reports what the agent says and does, the Supervisor appends
   it to the turn's events, and clients read it as the stream of the turn's
   task. If the Supervisor goes away, another one continues the turn from
   what was recorded.
6. When the harness asks a person, the turn waits for an answer, and its
   sandbox sleeps meanwhile. See [Approvals](../use/approvals.md).
7. When the runner reports that the turn has ended, the Supervisor ends the
   turn. The harness's conversation and the files stay in the sandbox for
   the next turn. A session with no running turn is put to sleep after a
   while, or when another sandbox needs its room: a
   [snapshot](../operate/storage.md#snapshots) holds its sandbox, which
   leaves its worker. The next message wakes the session, and the harness
   continues where it left off.

## Where things are kept

| What | Where | For how long |
| --- | --- | --- |
| Agents, model providers, MCP servers | PostgreSQL | Until deleted |
| Sessions, and how their turns ran: state, times, failures, token usage | PostgreSQL | With the session |
| What is said in a turn: the message, the answer, thoughts, tool calls, approval requests and answers | PostgreSQL, once the turn has ended | With the session |
| The events of a turn, which clients follow | The event log | An hour after the turn is recorded, by default |
| The conversation as the agent remembers it, and the session's files | The sandbox's home directory and its snapshot | Until the session ends |

Clients read a session's conversation as the tasks of its context over
A2A. See [Building on the core](../operate/building-on-the-core.md).

## Read on

- [Network and egress](../operate/egress.md): what a sandbox can reach, and
  how the egress gateway puts keys and headers into its requests.
- [Storage](../operate/storage.md): the database, the event log, and the
  snapshots of sleeping sessions.
- [Harness images](../operate/harness-images.md): how the runner talks to a
  harness, and what an image must provide.
