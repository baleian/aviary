---
title: What is Aviary
description: What Aviary does, what it leaves to you, who it is for and where it stands.
---

Aviary runs AI agent harnesses, such as OpenCode, Codex and Claude Code, on
Kubernetes, and serves each agent over the
[Agent2Agent (A2A) protocol](https://a2a-protocol.org). You describe an
agent once: a harness, a model at one of your providers, and its
instructions and MCP servers. Each conversation with it is a session, which
runs in a sandbox of its own: an
[Agent Substrate](https://github.com/agent-substrate/substrate) actor that
runs the harness in gVisor and keeps the conversation and its files between
messages.

## What it does

- **Every agent speaks A2A.** An agent gets an address and an Agent Card.
  Clients send it messages, stream its answers and cancel its turns, as
  version 1.0 of the protocol defines them.
- **A sandbox for every conversation.** No two sessions share a sandbox.
- **Asleep when idle.** An idle session is put to sleep as a snapshot that
  uses no CPU or memory. The next message wakes it on any worker that has
  room.
- **A bounded pool and a queue.** The installation sets how many workers
  hold awake sandboxes. A turn that finds no room waits in order, and idle
  sessions sleep to make room for it.
- **No keys in sandboxes.** Provider keys, MCP server headers and users'
  tokens never reach a sandbox: the egress gateway adds them to requests on
  their way out.
- **Controlled and traceable egress.** A sandbox reaches only the hosts that
  the installation and its turn allow, and every connection is logged with
  the turn, session, agent, space and user that it is for.
- **A person in the loop.** When a harness asks a person for permission,
  the turn waits for the answer while its sandbox sleeps.
- **Sign-in with your identity provider.** Callers can
  [sign in](../operate/sign-in.md) with OpenID Connect tokens, and their
  claims give them roles in [spaces](../operate/spaces.md).
- **Metrics.** The Supervisors report turns, queues, latencies, tokens and
  sandboxes to Prometheus.

[How it works](./how-it-works.md) shows the parts and follows a message from
a client to its sandbox and back.

## What it leaves to you

Aviary is a core to build on. It has no user accounts, teams or chat UI of
its own: it knows callers only by their tokens. An application adds these
around its API: see
[Building on the core](../operate/building-on-the-core.md).

## Who it is for

- **People who give agents work.** They register model providers, MCP
  servers and agents, and talk to the agents with the `aviary` command or
  any A2A client. See [Agents](../use/agents.md).
- **Platform engineers.** They install Aviary on a cluster, connect it to
  their database and storage, and decide what the sandboxes run and reach.
  See [Installation](../operate/installation.md).
- **Contributors.** They build, test and change Aviary. See
  [Contribute](../contribute/overview.md).

## Status

Aviary is at an early stage and has only run on a local cluster.

## Limitations

- **Secrets in the database, or a store per space.** Provider keys and
  header values are kept in Aviary's database, encrypted if they are given
  as secrets, or in a space's Vault or OpenBao. Other secret stores are not
  supported.
- **No inspection of what an agent sends.** The egress gateway reads only
  the requests to model providers and to MCP servers with headers; other
  HTTPS passes through unread.
- **No measured token usage.** A turn's usage is what its harness reports.
- **No copy of an ended session's files.** The sandbox is deleted with its
  snapshot.
- **Tested only on a local cluster.** Aviary has not run on a cloud
  provider's Kubernetes or under load.
