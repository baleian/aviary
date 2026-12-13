---
title: What is Aviary
description: What Aviary does, how you build your service on it, who it is for and where it stands.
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
  the installation allows, its model provider and its space's MCP servers.
  Every connection is logged with the turn, session, agent, space and user
  that it is for.
- **A person in the loop.** When a harness asks a person for permission,
  the turn waits for the answer while its sandbox sleeps.
- **Sign-in with your identity provider.** Callers can
  [sign in](../operate/sign-in.md) with OpenID Connect tokens, and their
  claims give them roles in [spaces](../operate/spaces.md).
- **Metrics.** The Supervisors report turns, queues, latencies, tokens and
  sandboxes to Prometheus.

[How it works](./how-it-works.md) shows the parts and follows a message from
a client to its sandbox and back.

## Build your service on it

Install Aviary as the platform of your agents, and connect your own
applications to it. They register agents, model providers and MCP servers
over `/v1`, call the agents over A2A, and follow each turn as it runs. Around
that, your application gives its users what they need, such as their
accounts, their teams and the screens they work in. See
[Building on the core](../operate/building-on-the-core.md).

## Who it is for

- **Platform engineers.** They install Aviary on a cluster, connect it to
  their database, storage and identity provider, and decide what the
  sandboxes run and reach. See [Installation](../operate/installation.md).
- **Application developers.** They register agents and call them from their
  own applications and agents over A2A. See
  [Agents](../use/agents.md#call-it) and
  [Building on the core](../operate/building-on-the-core.md).
- **Contributors.** They build, test and change Aviary. See
  [Contribute](../contribute/overview.md).

The `aviary` command, with its [terminal UI](../use/terminal-ui.md), manages
an installation and talks to its agents from a terminal.

## Terms

| Term | Means |
| --- | --- |
| Space | A group of agents, model providers and MCP servers, with its own editors and members. |
| Agent | A harness with a model, instructions and MCP servers, served over A2A. |
| Harness | The agent program, such as OpenCode, Codex or Claude Code, packaged in an image. |
| Model provider | An endpoint of models, with the key and headers that its requests carry. |
| Session | A conversation with an agent, in a sandbox of its own. An A2A context. |
| Turn | One message to a session and the agent's work on it. An A2A task. |
| Sandbox | Where a session's harness runs: an Agent Substrate actor in gVisor. It sleeps as a snapshot while the session is idle. |
| Worker | A pod that holds awake sandboxes. |

## Status

Aviary is at an early stage and has only run on a local cluster.

## Limitations

- **Secrets in the database, or a store per space.** Provider keys and
  header values are kept in Aviary's database, encrypted if they are given
  as secrets, or in a space's Vault or OpenBao. Other secret stores are not
  supported.
- **No inspection of what an agent sends.** The egress gateway reads only
  the requests to model providers and MCP servers; other HTTPS passes
  through unread.
- **No measured token usage.** A turn's usage is what its harness reports.
- **Forks from the last turn alone.** A session cannot be forked from an
  earlier message. That may come once ACP lets a client fork a harness's
  session at a given point: see its
  [session fork RFD](https://agentclientprotocol.com/rfds/session-fork).
- **An ended session's files last as long as its snapshot.** They are
  deleted with the snapshot, after `sandbox.snapshotRetentionSeconds`.
- **Tested only on a local cluster.** Aviary has not run on a cloud
  provider's Kubernetes or under load.
