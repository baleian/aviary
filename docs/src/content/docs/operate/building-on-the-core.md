---
title: Building on the core
description: How an application adds users, teams and sign-in around Aviary's API, and reads its conversations.
---

Aviary is the core of an agent platform: it runs agents and lets clients
talk to them, and has no notion of who the clients are. An application that
serves people adds that around it, with a database of its own and Aviary's
API behind it. This page describes the usual parts.

## Authentication

Callers can [sign in](./sign-in.md) to the API with the tokens of your
identity providers. An application's backend then calls it with a token of
its own, as a service.

Without sign-in, the API authenticates no one. Run it where only the
application reaches it, and put the application, or something that
authenticates callers, in front of anything that people reach:

- **The application calls the API itself**, from its backend, with the
  Supervisors' Service inside the cluster. People sign in to the application,
  which decides what each may do and calls the API for them.
- **A gateway forwards the calls**, such as an API gateway or an
  authenticating proxy, which checks each caller before it passes a request
  on. A gateway that also speaks A2A, such as an AI gateway, can forward the
  agents' A2A endpoints as they are.

Either way, set `supervisor.url` to the address at which the clients reach
the agents, which their Agent Cards name.

Agents call other agents over A2A from their sandboxes, as their sessions,
and nothing else: the API tells their requests by the egress gateway's mark
and Agent Substrate's token. See
[Agents that call agents](./egress.md#agents-that-call-agents).

## Users, teams and projects

Aviary's agents, model providers and MCP servers belong to
[spaces](./spaces.md), and are named by IDs. An application maps its teams
or projects onto spaces, and keeps its own records by those IDs:

- a table of its projects or teams, and of the space of each;
- its own names for them, such as a name that is unique in a project, since
  Aviary's names are free text that need not be unique;
- which user began each session, unless callers sign in to Aviary, whose
  sessions then belong to their owners: the session's ID is the A2A context
  of its first message's task.

The application lists a team's sessions from its own records, or from
`GET /v1/agents/{agent}/sessions` for each of the team's agents.

## Conversation history

Aviary keeps what is said and done in each turn with its session. An
application shows a session's conversation:

1. List its turns with
   [`GET /v1/sessions/{session}/turns`](../reference/api/sessions.md#turns),
   the newest first, a page at a time: each has the message that began it,
   as its sender sent it, and its items: what the agent said and thought,
   its tool calls and its plan. A turn that the agent no longer remembers,
   as after its sandbox went back to an earlier snapshot, has
   [`forgotten_at`](../reference/api/sessions.md#what-the-agent-forgets):
   the application can show it apart, so that people know what the agent
   can still refer to.
2. Follow a running turn over A2A with `SubscribeToTask`, or send with
   `SendStreamingMessage`, and ask for the
   [activity extension](../reference/extensions/activity/v1.md) to show its
   events as they come.

A client that knows only A2A reads the messages of each task's `history`
with `ListTasks`.

A client that loses its stream reads the task again with `GetTask`, which
has everything said so far, and follows it with `SubscribeToTask`.

## Who sent what out

The egress gateway's log names the turn, session and agent of every
connection and request that leaves a sandbox, and the turn's sender where
callers sign in. Otherwise the application's records of who sent each
message name the user. See [The log](./egress.md#the-log).

## Metrics

The [metrics](../reference/metrics.md) are by harness, not by agent or
team. An application that charges its teams for tokens reads each turn's
usage from its task, in the activity extension's turn record, and adds it up
by its own records.
