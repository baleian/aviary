---
title: How it works
description: The parts of Aviary, and the path of a message from a client to its session's sandbox and back.
---

Aviary runs each conversation in its own sandbox. Your application talks
to the Supervisor over A2A and uses `/v1` to manage agents and sessions.

![The parts of Aviary, and what each of them talks to](../../../assets/diagrams/architecture.svg)

- The **Supervisor** queues turns and serves the API.
- **[Agent Substrate](https://github.com/agent-substrate/substrate)** runs
  sandboxes on workers. Each sandbox has its own home directory.
- The **runner** inside each sandbox drives the agent's **harness** over
  the [Agent Client Protocol](https://agentclientprotocol.com).
- The **egress gateway** limits the hosts a sandbox can reach. It adds
  credentials to outgoing requests and logs connections.

## The path of a turn

![The six steps of a turn, from a client's message to the end of the turn](../../../assets/diagrams/turn.svg)

1. **Send.** A client sends a message over A2A. A message without a
   context starts a session.
2. **Queue.** The turn waits for earlier turns in the session and for
   [room on a worker](../operate/capacity.md).
3. **Wake.** Substrate creates the sandbox or wakes it from a snapshot.
4. **Run.** The runner passes the message to the harness. The harness
   reaches the model provider and MCP servers through the egress gateway.
5. **Stream.** Clients follow the task as the agent works. The agent can
   [ask for approval](../use/approvals.md) before it continues.
6. **End.** The Supervisor saves the result. The sandbox keeps the
   conversation and files for the next turn.

## Where things are kept

| What | Where | For how long |
| --- | --- | --- |
| Agents, model providers and MCP servers | PostgreSQL | Until deleted |
| Messages, answers and agent activity | PostgreSQL | Until the session record is deleted |
| Live output and session updates | Valkey or Redis | Until the [stream expires](../reference/configuration.md#event-log) |
| The agent's memory and files | The sandbox and its [snapshots](../operate/storage.md#snapshots) | Until the sandbox and its snapshots are deleted |

## Read on

- [Network and egress](../operate/egress.md): what a sandbox can reach, and
  how the egress gateway adds keys and headers to its requests.
- [Storage](../operate/storage.md): the database, the event log, and the
  snapshots of sleeping sessions.
- [Harness images](../operate/harness-images.md): how the runner talks to a
  harness, and what an image must provide.
