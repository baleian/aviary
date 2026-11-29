---
title: Concepts
description: The terms that the rest of the documentation uses.
---

## Project

A project holds what a team works with: its model providers, MCP servers,
secret stores and agents, and the members who may use them. A member is a
user or a group, and its [role](../use/projects.md#roles), or its own
permissions, decides what it may do in the project. Administrators create
projects.

## Model provider

A model provider is the base URL of a model endpoint and its API key, so it
can be a provider's API, an AI gateway or your own model server. A project
registers its providers. No sandbox holds a provider's key: the egress
gateway adds it to a turn's model requests on their way out. See
[Model providers](../use/model-providers.md).

## Agent

An agent is what a session talks to: a harness, a model at one of the
project's providers and, optionally, instructions and MCP servers. See
[Agents](../use/agents.md).

## Harness

A harness is the agent program that runs a session's turns, such as
OpenCode, Codex or Claude Code. The installation lists the harnesses that
agents can use, each with its image. See
[Harness images](../operate/harness-images.md).

## Session

A session is one conversation with an agent. It belongs to the user who
created it and runs in its own sandbox, which keeps the conversation and the
session's files between turns. See [Sessions and turns](../use/sessions.md).

## Turn

Each message that a user sends is a turn. A turn runs as soon as a worker
has room for its session's sandbox, and waits in a queue until then. While
it runs, what the agent says and does is streamed as events. Once it ends,
it stays in the conversation.

## Sandbox

A session's sandbox is an Agent Substrate actor that runs the agent's
harness, with its own home directory. An idle session is put to sleep: a
snapshot holds its sandbox, which leaves its worker, and the next turn
wakes it on a worker that has room. See
[Sessions and storage](../operate/storage.md).

## Approval

An agent acts without asking. When its harness still asks a person, for
example to approve a plan, the turn waits until someone answers. See
[Approvals](../use/approvals.md).

## Surface

An agent can draw a chart, a table or a form in the conversation, and wait
on a form until someone answers it. See [Surfaces](../use/surfaces.md).

## MCP server

A project registers MCP servers by their URL. An agent names the servers
that its sessions start with, and a session can turn any of the project's
servers on or off. See [MCP servers](../use/mcp-servers.md).

## Secret store

A project that keeps its secrets in its own store can register the store,
and then give a secret's location instead of the secret itself. See
[Secret stores](../use/secret-stores.md).

## The parts of an installation

- The **Supervisor** serves the API, records the turns, keeps the queue, and
  has Agent Substrate create, wake and put to sleep the sandboxes.
- The **runner** runs in each sandbox. It starts the harness and reports
  what the agent does.
- Agent Substrate's **workers** hold the sandboxes while they are awake, and
  its **egress gateway** is the only way out of a sandbox.
- The **object storage** keeps the snapshots of sleeping sandboxes, once
  Substrate uploads them, and the files that messages carry.

[How it works](./how-it-works.md) shows how they fit together.
