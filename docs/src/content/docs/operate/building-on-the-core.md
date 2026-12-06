---
title: Building on the core
description: How an application adds users, teams and sign-in around Aviary's API, and reads its conversations.
---

Aviary is the core of an agent platform: it runs agents and lets clients
talk to them, but has no user accounts or teams. An application that serves
people adds these around it, with a database of its own and Aviary's API
behind it.

## Authentication

Callers can [sign in](./sign-in.md) to the API with the tokens of your
identity providers, and an application's backend calls it with a service
token of its own.

Without sign-in, the API authenticates no one. Run it where only the
application reaches it, and put something that authenticates callers in
front of anything that people reach:

- **The application calls the API itself**, from its backend, through the
  Supervisors' Service. People sign in to the application, which decides
  what each may do.
- **A gateway forwards the calls**, such as an API gateway or an
  authenticating proxy. A gateway that speaks A2A, such as an AI gateway,
  can forward the agents' A2A endpoints as they are.

Either way, set `supervisor.url` to the address at which clients reach the
agents, which their Agent Cards name.

## Users, teams and projects

Agents, model providers and MCP servers belong to [spaces](./spaces.md) and
are named by IDs. An application maps its teams or projects onto spaces,
and keeps its own records by those IDs:

- its projects or teams, and the space of each;
- its own names for them, since Aviary's names need not be unique;
- which user began each session, unless callers sign in to Aviary, which
  then records each session's owner. A session's ID is the A2A context of
  its first task.

## Conversation history

Aviary keeps what is said and done in each turn with its session. To show a
session's conversation:

1. List its turns with
   [`GET /v1/sessions/{session}/turns`](../reference/api/sessions.md#turns),
   newest first, a page at a time. Each has the message that began it and
   what the agent said, thought and called. A turn that the agent no longer
   remembers, such as after its sandbox went back to an earlier snapshot,
   has [`forgotten_at`](../reference/api/sessions.md#what-the-agent-forgets).
2. Follow a running turn over A2A with `SubscribeToTask`, or send with
   `SendStreamingMessage`, and ask for the
   [activity extension](../reference/extensions/activity/v1.md) to see its
   events as they come.

A client that knows only A2A can read each task's `history` with
`ListTasks`.

## Who sent what out

The egress gateway's [log](./egress.md#the-log) names the turn, session and
agent of every connection and request that leaves a sandbox, and the turn's
sender where callers sign in. Otherwise, the application's own records of
who sent each message name the user.

## Metrics

The [metrics](../reference/metrics.md) are by harness, not by agent or
team. To charge teams for tokens, read each turn's usage from the activity
extension's turn record, and add it up by your own records.
