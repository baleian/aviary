---
title: Capacity
description: How many sessions run at once, how turns wait for room, and the limits that bound a turn.
---

Size the worker pool for the sandboxes that need to be awake at the
same time. Sleeping sandboxes take no room on a worker.

## Workers and sandboxes

A sandbox must fit on a single worker. To run more sessions at once,
[add workers](../reference/configuration.md#workers) or adjust the
[resource limits](../reference/configuration.md#harnesses-and-sandboxes)
of the sandboxes.

## Turns

Each session runs one turn at a time. A turn waits for earlier turns in
its session and for a worker with room. Aviary takes turns among senders
and can put idle sandboxes to sleep to make room.

One sender can use only a [part](../reference/configuration.md#per-sender-limits)
of the workers and the queue, so others can still start turns. A sender's
turns can thus wait even when a worker has room. The app shows what a turn
waits for.

Turns that wait too long [expire](../reference/configuration.md#limits). To
see how many can start in time, multiply the places on the workers by the
wait and divide by how long a turn takes. With 8 places and an hour, that is
48 turns of 10 minutes.

A turn that hangs keeps its room until it has gone
[without progress](../reference/api/sessions.md#turns-without-progress) for
too long. You can also [limit](../reference/configuration.md#limits) how long
a turn runs.

More sessions at work also write more to the database. Size it along with
the workers.

## Idle sessions

A shorter [idle timeout](../reference/configuration.md#harnesses-and-sandboxes)
frees room sooner. A longer one avoids waking the sandbox between messages.

A session with [background work](../use/conversations.md#background-work)
is not idle. It keeps its room until the work ends, even if other turns
wait. To bound this, set how long a session is
[kept without a message](../reference/configuration.md#harnesses-and-sandboxes).
The session then ends with its work.

## Storage

Size the database and object store for the number of active senders and
the history you keep. Monitor free space in each. By default, no limit
applies to what [one sender](../reference/configuration.md#storage-per-sender)
keeps.
Allow for running tasks, database indexes, backups and sandbox snapshots.

## The Supervisors

Run [multiple Supervisors](../reference/configuration.md#supervisor) so
another can take over if one stops. A turn can continue only if the
runner still has the same execution and its history.

With two or more replicas, the chart favors separate nodes and sets a
disruption budget of one unavailable Supervisor. Leave room for one
extra pod during rolling updates. The new pod must pass the
[readiness check](../reference/api/overview.md) before an old one stops.

Each Supervisor holds up to 1,024
[open requests](../reference/api/overview.md#concurrent-requests). A window
of the app takes two, and a third while its turn runs. Allow about 150 KiB
of memory for each. Each stream of a session or a task also takes a
connection to Valkey or Redis.

Each Supervisor opens as many connections to PostgreSQL as its node has
CPUs, and at least four. Requests wait for each other when all of them are
in use. If
[`aviary_database_wait_seconds_total`](../reference/metrics.md#requests)
grows by more than a second per second, the database is slow or there are
too few connections. Another Supervisor adds more.

Allow memory for the largest task a client reads. A single response can
include the same text in history, artifacts and activity. On cgroup v2,
the Supervisor sets Go's soft memory limit to two thirds of the container
limit at startup unless `GOMEMLIMIT` is set.

[Observability](./observability.md) shows how full the queue and the
workers are.
