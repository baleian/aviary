---
title: Troubleshooting
description: What to check when messages are refused, turns fail, or agents cannot reach what they need.
---

Check the [turn](../reference/api/sessions.md#turns) or the task's
[activity extension](../reference/extensions/activity/v1.md#the-turn-of-a-task)
for the cause of a failure.

## Before retrying a turn

If `execution` is `unknown`, check the destination service before
repeating the work, even if the task was cancelled. The
[egress log](./egress.md#the-log) can show that a request left the sandbox.
Only the destination can confirm whether it took effect.

## A session is quarantined

Aviary could not confirm that a turn stopped. Later turns stay queued.
You cannot answer the turn or open its workspace.

1. Find `stop unconfirmed, session quarantined` in the Supervisor logs.
   Identify the session, turn, reason and actor UID.
2. Restore connectivity to PostgreSQL, the event log and Substrate.
   Aviary checks again and releases the session once it confirms the stop
   and saves the result.
3. If the session stays blocked, compare the actor UID in Substrate with
   `actor_uid` in the log. **If either UID is missing or they differ,
   leave the actor alone.** Another sandbox can have the same name.
   Ask the Substrate operator to locate the original actor.

Deleting the original sandbox can destroy its files and memory. If you
accept that loss, require a matching UID on the delete request. Verify
that the turn ended before retrying work. Never edit the database to
release a session.

## Messages are refused with `queue_full`

Check for turns waiting for input. You can still answer requests and
cancel tasks. If workers are full, [add workers or let idle sessions
sleep sooner](./capacity.md).

## Messages are refused with `sender_queue_full`

Wait for queued turns to start or cancel unneeded tasks. If users share
a service credential, they share the [per-sender limit](../reference/configuration.md#per-sender-limit).
Limit submissions per user in the application or have users sign in individually.

## Turns end as `expired`

The turn waited in the queue for longer than the installation allows,
because no worker had room. See [Capacity](./capacity.md).

## Turns fail with `startup_timed_out`

The harness was not ready in time. The failure's message says what the turn
waited for, such as a worker with room or the harness image, which a worker
pulls the first time it runs it. Raise the startup limit in
[Limits](../reference/configuration.md#limits) if images are large.

"Waiting for session activity" means that the agent has changed while its
[background work](../reference/api/sessions.md#background-work) goes on. Stop
the work, or send the message again once it has ended.

## Turns fail with `harness_error`

The harness could not start, or the model provider refused its requests.
The failure's message has the provider's error. Check the provider's URL,
key and model name: [`POST /v1/providers/check`](../reference/api/registry.md#check-a-provider)
tells whether the endpoint answers and which models it lists.

## An agent cannot reach a host

A sandbox reaches only the [allowed hosts](./egress.md#allowed-hosts), and
cannot resolve the names of any other. Add the host to
`egress.allowedHosts`. Name a Service in the cluster by its full name, such
as `models.llm.svc.cluster.local`, and a host by name, not by IP address.

## An MCP server's tools are missing

- A server at a URL needs a harness that supports MCP over HTTP: each turn
  says when a server was left out for this.
  [`POST /v1/mcp-servers/check`](../reference/api/registry.md#check-an-mcp-server)
  tells whether the server answers and which tools it lists.
- A command started with `npx` or `uvx` downloads its package: allow the
  package registry's host. A server that takes too long to start is left out
  of the turn.

## The API refuses secrets

The installation has no encryption key: see
[Encryption keys](./installation.md#encryption-keys).

## The agent forgot earlier turns

A turn that failed with `sandbox_lost` lost its sandbox, and the agent
remembers nothing that was only in it: the next turn gets a new sandbox. The
session's turns stay in the database, marked as
[forgotten](../reference/api/sessions.md#what-the-agent-forgets).

## Turns fail partway where callers sign in

A turn whose provider or MCP servers take [users' tokens](./sign-in.md#users-tokens)
fails once its sender's token expires. The sender's next message brings a
new token. Longer token lifetimes at the identity provider allow longer
turns.
