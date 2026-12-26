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

Aviary could not confirm that a turn stopped, as when it cannot reach the
session's sandbox. The agent's files are kept. Later turns stay queued, and
you cannot answer the turn or open its workspace.

1. Find `stop unconfirmed, session quarantined` in the Supervisor logs.
   Identify the session, turn, reason and actor UID.
2. Restore connectivity to PostgreSQL, the event log and Substrate.
   Aviary keeps asking. Once the sandbox answers, Aviary ends what still
   runs the turn, saves the result and releases the session.
3. If the sandbox does not come back, cancel the queued turns and
   [end the session](../reference/api/sessions.md). It ends at once. The
   sandbox is deleted with its files as soon as Substrate can, and the turn
   ends then. The owner of the session can do this too.

If the turn does not end after that, compare the actor UID in Substrate with
`actor_uid` in the log. If they differ, leave the actor alone and ask the
Substrate operator to locate the original one. Verify that the turn ended
before retrying work. Never edit the database to release a session.

## Turns fail with `out_of_memory`

The session's sandbox reached its memory limit, and Substrate ended it. The
next turn wakes it as it was when it last slept: files that the agent wrote
since are lost. Background work that ran in the sandbox ends with the same
`stop_reason`, also while no turn ran.

Have the agent do less at once, or give its harness a
[larger sandbox](../reference/configuration.md#harnesses-and-sandboxes). To
notice such crashes, watch
[`aviary_sandboxes_crashed_total`](../reference/metrics.md#turns).

The nodes of the workers need a kernel that reports
[memory pressure](https://docs.kernel.org/accounting/psi.html) (PSI).
Without it, a sandbox that runs out of memory can restart its worker. The
other sandboxes on that worker then crash too, and turns fail with
`sandbox_lost`.

## Messages are refused with `queue_full`

Check for turns waiting for input. You can still answer requests and
cancel tasks. If workers are full, [add workers or let idle sessions
sleep sooner](./capacity.md).

## Messages are refused with `sender_queue_full`

Wait for queued turns to start or cancel unneeded tasks. If users share
a service credential, they share the [per-sender limit](../reference/configuration.md#per-sender-limits).
Limit submissions per user in the application or have users sign in individually.

## Turns stay queued

The app shows below the message what it waits for. If it lists your other
sessions, open one and wait for its turn, stop its [background
work](../use/conversations.md#background-work), such as a development
server, or close its terminal. If no worker has room, see
[Capacity](./capacity.md).

## Turns end as `expired`

The turn [stayed queued](#turns-stay-queued) for longer than the
installation allows.

## Turns fail with `startup_timed_out`

The harness was not ready in time. The failure's message says what the turn
waited for, such as a worker with room or the harness image, which a worker
pulls the first time it runs it. Raise the startup limit in
[Limits](../reference/configuration.md#limits) if images are large.

"Waiting for session activity" means that the agent has changed while its
[background work](../reference/api/sessions.md#background-work) goes on. Stop
the work, or send the message again once it has ended.

## Turns fail with `stalled`

The harness reported nothing for as long as the installation allows, as when a
command waits for input. The turn's last tool call shows where it stopped. The
agent's files are kept, so a new message can go on from there. If commands
take that long without printing anything, have them print their progress, or
raise the limit in [Limits](../reference/configuration.md#limits).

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
fails once its sender's last token expires. Its requests to the model then get
`403` with `egress denied`. Keep the app open while the turn runs, or give the
provider or the server a key of its own.
