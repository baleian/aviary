---
title: Troubleshooting
description: What to check when messages are refused, turns fail, or agents cannot reach what they need.
---

A turn that does not complete says why in its task: its state, and for a
failed turn a `failure` with a reason and a message, in the
[activity extension](../reference/extensions/activity/v1.md#the-turn-of-a-task).
`GET /v1/sessions/{session}/turns` has the same. The Supervisors log every
failed turn, and the [egress log](./egress.md#the-log) every connection that
leaves a sandbox.

## Messages are refused with `queue_full`

Too many turns wait for room on the workers. Clients should retry later. Add
workers, or let idle sessions sleep sooner: see
[Capacity](./capacity.md).

## Turns end as `expired`

The turn waited in the queue for longer than the installation allows,
because no worker had room. See [Capacity](./capacity.md).

## Turns fail with `startup_timed_out`

The harness was not ready in time. The failure's message says what the turn
waited for, such as a worker with room or the harness image, which a worker
pulls the first time it runs it. Raise the startup limit in
[Limits](../reference/configuration.md#limits) if images are large.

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
