---
title: How it works
description: The parts of Aviary, and the path of a message from the API to its session's sandbox and back.
---

![The parts of Aviary, and what each of them talks to](../../../assets/diagrams/architecture.svg)

Clients call the **Supervisor**'s API. The Supervisor has
[Agent Substrate](https://github.com/agent-substrate/substrate) run a
**sandbox** for each session on one of the installation's **workers**: an
actor that runs the agent's harness in gVisor, with its own home directory.
The Supervisor hands the session's turns to the **runner** in the sandbox
through Substrate's router. The **object storage**, a volume or an S3
bucket, keeps the snapshots of sleeping sandboxes once Substrate uploads
them, so a session can wake on any worker that has room. It also keeps the files that messages carry.

A sandbox reaches the outside only through Substrate's **egress gateway**,
and only the hosts that the installation and its turn allow. For each
connection and request, the gateway asks a Supervisor whom it is for and
logs the answer. It gets the secrets of the turn's provider and MCP servers
from a Supervisor too, and adds them to the requests. The Supervisor runs
as many replicas as the installation sets, and any replica serves any
request.

## The path of a turn

![The path of a turn, from a client's message to its last event](../../../assets/diagrams/turn.svg)

1. A client creates a project with a model provider and an agent that uses
   one of the provider's models, creates a session with the agent, and
   sends the session a message.
2. The **Supervisor** records the message as a turn and queues it. A
   Supervisor has Substrate create the session's **sandbox** from the
   template of the agent's harness, or wake it if it sleeps, on a worker
   that has room, and the turn leaves the queue. Queued turns run in the
   order they were sent; [Capacity](../operate/capacity.md#turns) describes
   what happens when no worker has room.
3. The Supervisor follows the turn until it ends, and hands it to the
   **runner** in the sandbox. The runner starts the **harness** on the first
   turn and talks to it over the
   [Agent Client Protocol](https://agentclientprotocol.com), so the runner
   works with any harness that speaks it.
4. The harness works on the message in its home directory, `/home`. It
   reaches the agent's provider and the session's MCP servers at their URLs
   through the [egress gateway](../operate/egress.md), which replaces the
   placeholders that the harness sends with the real secrets.
5. The runner reports what the agent does, the Supervisor records it, and
   the client reads it as a stream of events. If the Supervisor goes away,
   another one continues the turn from what was recorded.
6. When the runner reports that the turn has ended, the Supervisor ends the
   turn and stores what the agent said and did. The harness and the files
   stay in the sandbox for the next turn. A session with no running turn is
   put to sleep after a while, or when another sandbox needs its room: a
   [snapshot](../operate/storage.md#the-snapshot) holds its sandbox, which
   leaves its worker. The next message wakes the session on a worker that
   has room, and the harness continues where it left off.

## What the Supervisor connects to

The Supervisor keeps its records in a database and the events of running
turns in an event log, and reaches each through a plugin. The included
plugins support PostgreSQL and MySQL for the database, and Valkey or Redis
for the event log. Each needs only a URL, so both can be managed services.
[Plugins](../operate/plugins.md) lists the tested products and versions,
and describes how to connect other products.

## Read on

- [Network and egress](../operate/egress.md): what a sandbox can reach, and
  how the egress gateway adds the secrets of providers and MCP servers to
  its requests.
- [Sessions and storage](../operate/storage.md): when sessions sleep, what
  their snapshots keep, and where their files are stored.
- [Harness images](../operate/harness-images.md): how the runner talks to a
  harness, and what an image must provide.
- [Plugins](../operate/plugins.md): how the Supervisor reaches its database,
  its event log, secret stores and the identity provider.
