---
title: How it works
description: The parts of Aviary, and the path of a message from a client to its session's sandbox and back.
---

![The parts of Aviary, and what each of them talks to](../../../assets/diagrams/architecture.svg)

- **The Supervisor** serves the API: `/v1` to register model providers, MCP
  servers and agents, and A2A to talk to the agents. It queues and runs the
  turns. It can run as several replicas, any of which serves any request.
- **[Agent Substrate](https://github.com/agent-substrate/substrate)** runs a
  **sandbox** for each session on the installation's **workers**: an actor
  that runs the agent's harness in gVisor, with its own home directory.
- **The runner** in each sandbox takes the session's turns from the
  Supervisor and drives the **harness** over the
  [Agent Client Protocol](https://agentclientprotocol.com).
- **The egress gateway** of Substrate is a sandbox's only way out. It lets
  through only the hosts that the installation and the turn allow, adds the
  keys and headers that the Supervisor gives it, and logs every connection.
- **PostgreSQL** keeps the agents, the sessions and their turns; an
  **event log**, Valkey or Redis, carries what is said in running turns; an
  **object storage** keeps the snapshots of sleeping sandboxes.

## The path of a turn

1. A client sends an agent a message over A2A. A message without a context
   begins a session; one with a context continues that session.
2. The Supervisor records the message as the session's next turn and queues
   it. When a worker has room, Substrate creates the session's sandbox, or
   wakes it if it sleeps. Turns leave the queue in the order they were sent;
   see [Capacity](../operate/capacity.md).
3. The Supervisor hands the turn to the runner, with the agent's
   instructions, model and MCP servers. The runner starts the harness on the
   first turn, and resumes it on later ones.
4. The harness works in its home directory, `/home`. It reaches the model
   provider and MCP servers through the [egress gateway](../operate/egress.md),
   which replaces the placeholders that the harness sends with the real keys
   and headers.
5. The runner reports what the agent says and does, and clients follow it as
   the stream of the turn's task. If a Supervisor goes away, another one
   continues the turn.
6. If the harness asks a person for permission, the turn waits for an
   answer, and its sandbox sleeps meanwhile. See
   [Approvals](../use/approvals.md).
7. When the turn ends, the conversation and files stay in the sandbox for the
   next turn. A session with no running turn is put to sleep after a while:
   a [snapshot](../operate/storage.md#snapshots) holds its sandbox, and the
   next message wakes it where it left off.

## Where things are kept

| What | Where | For how long |
| --- | --- | --- |
| Agents, model providers, MCP servers | PostgreSQL | Until deleted |
| Sessions, and how their turns ran | PostgreSQL | With the session |
| What is said in a turn: the message, the answer, thoughts, tool calls and approvals | PostgreSQL, once the turn has ended | With the session |
| The events of a running turn, which clients follow | The event log | An hour after the turn ends, by default |
| The conversation as the agent remembers it, and the session's files | The sandbox's home directory and its snapshot | Until the session ends |

## Read on

- [Network and egress](../operate/egress.md): what a sandbox can reach, and
  how the egress gateway adds keys and headers to its requests.
- [Storage](../operate/storage.md): the database, the event log, and the
  snapshots of sleeping sessions.
- [Harness images](../operate/harness-images.md): how the runner talks to a
  harness, and what an image must provide.
