---
title: What is Aviary
description: What Aviary does, who it is for and where it stands.
---

Aviary runs AI agent harnesses, such as OpenCode, Codex and Claude Code, on
Kubernetes. Each message that a user sends is a turn. Each session runs its
turns in its own sandbox, an
[Agent Substrate](https://github.com/agent-substrate/substrate) actor that
runs the agent's harness in gVisor and keeps the conversation and the
session's files between turns.

## What it does

Aviary is built to run agents for many users on your own infrastructure:

- **Controlled egress.** An agent reaches only the hosts that the
  installation and its turn allow, and every connection that leaves a
  sandbox is logged with its turn and user.
- **No keys in sandboxes.** Each agent uses a model at a provider that its
  project registers, and no sandbox holds the provider's API key.
- **Persistent sessions.** Sessions continue across turns, and their
  conversations can be read back through the API.
- **Sleeping sessions.** An idle session is put to sleep: a snapshot holds
  it, so it uses no CPU or memory. The next turn wakes it on any worker that
  has room.
- **A bounded pool.** The installation sets the number and size of the
  workers that hold awake sandboxes.
- **A queue.** A turn whose sandbox finds no worker with room waits in
  order, and idle sessions are put to sleep to make room for it.
- **Approval.** Agents act without asking. When a harness asks a person,
  for example to approve a plan, the turn waits for an answer.
- **Access control.** With an identity provider, callers are authenticated
  and limited to what they may do in each project.
- **Replaceable Supervisors.** Supervisors can be replaced while turns run.

[How it works](./how-it-works.md) follows a message from the API to its
sandbox and back.

## Who it is for

- **People who give agents work.** They connect their model providers,
  describe their agents, and work with them in the web UI. See
  [Use Aviary](../use/web-ui.md). Aviary runs in a Kubernetes cluster, and
  the [quick start](./quick-start.md) creates one on your machine.
- **Platform engineers.** They install Aviary on a cluster for the users of
  an organization, connect it to their database, identity provider and
  storage, and decide what the sandboxes run and reach. See
  [Operate Aviary](../operate/installation.md).
- **Contributors.** They learn how the parts fit together, build and test
  them, and extend them. See [Contribute](../contribute/overview.md).

## Status

Aviary is at an early stage and has only run on a local cluster.

## Limitations

- **No inspection of what an agent sends.** Aviary does not read what a
  sandbox sends over HTTPS. The egress gateway reads only the HTTPS requests
  to the hosts that get secrets.
- **No measured token usage.** A turn's usage is what its harness reports.
- **No copy of an ended session's files.** The sandbox is deleted with its
  snapshot, and Aviary keeps no copy.
- **Secrets by host.** The egress gateway puts a secret into every request
  to its host that has the secret's header, whatever the path: see
  [Network and egress](../operate/egress.md#secrets).
- **Tested only on a local cluster.** Aviary has not run on a cloud
  provider's Kubernetes or under load, and its object storage has not been
  tested on a network file system or a cloud provider's bucket.
