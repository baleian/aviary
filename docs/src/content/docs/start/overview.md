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
  Clients send it messages, stream its answers, follow its turns and cancel
  them, as version 1.0 of the protocol has it.
- **A sandbox for every conversation.** No two sessions share a sandbox.
- **Asleep when idle.** An idle session is put to sleep: a snapshot holds
  it, so it uses no CPU or memory. The next message wakes it on any worker
  that has room.
- **A bounded pool and a queue.** The installation sets the number and size
  of the workers that hold awake sandboxes. A turn that finds no room waits
  in order, and idle sessions sleep to make room for it.
- **No keys in sandboxes.** The keys of model providers, the header values
  of MCP servers and the users' tokens never reach a sandbox: the egress
  gateway puts them into the requests on their way out.
- **Controlled and traceable egress.** A sandbox reaches only the hosts
  that the installation and its turn allow, and the gateway logs every
  connection and request with the turn, session, agent, space and user that
  it is for.
- **A person in the loop.** Harnesses run without asking. When one asks a
  person anyway, the turn waits for the answer, and its sandbox sleeps
  meanwhile.
- **Sign-in with your identity provider.** Callers can
  [sign in](../operate/sign-in.md) with the OpenID Connect tokens of your
  identity providers.
- **Metrics.** The Supervisors report turns, queues, latencies, tokens and
  sandboxes to Prometheus.

[How it works](./how-it-works.md) follows a message from a client to its
sandbox and back.

## What it leaves to you

Aviary is a core to build on. It knows its callers only by their tokens,
and keeps no conversations:

- **Roles by claims.** Where callers sign in, the claims of their tokens
  make them administrators, or editors and members of
  [spaces](../operate/spaces.md), which the installation declares. Aviary
  keeps no users or teams of its own. Without sign-in, the API serves
  whoever reaches it, except that agents in sandboxes may call only other
  agents.
- **No conversation history.** What is said in a turn is kept for an hour
  after the turn ends, for clients that follow it. The harness keeps the
  conversation in the sandbox, for the agent; Aviary has no API that reads
  it back.

[Building on the core](../operate/building-on-the-core.md) describes how an
application adds these around Aviary.

## Who it is for

- **People who give agents work.** They register model providers, MCP
  servers and agents, and talk to the agents with the `aviary` command or
  any A2A client. See [Agents](../use/agents.md). The
  [quick start](./quick-start.md) runs Aviary in a cluster on your machine.
- **Platform engineers.** They install Aviary on a cluster, connect it to
  their database and storage, and decide what the sandboxes run and reach.
  See [Installation](../operate/installation.md).
- **Contributors.** They learn how the parts fit together, build and test
  them, and change them. See [Contribute](../contribute/overview.md).

## Status

Aviary is at an early stage and has only run on a local cluster.

## Limitations

- **Secrets in the database, or a store per space.** The keys of model
  providers and the header values are kept in Aviary's database, encrypted
  if they are given as secrets, or in a space's Vault or OpenBao. Other
  secret stores are not supported.
- **No inspection of what an agent sends.** The egress gateway reads only
  the requests to the model provider and to MCP servers with headers; other
  HTTPS passes through unread.
- **No measured token usage.** A turn's usage is what its harness reports.
- **No copy of an ended session's files.** The sandbox is deleted with its
  snapshot, and Aviary keeps no copy.
- **Tested only on a local cluster.** Aviary has not run on a cloud
  provider's Kubernetes or under load.
