---
title: Capacity and availability
description: How many turns run at once, what waits, and what happens when part of Aviary is replaced.
---

## Turns

A turn runs in its session's sandbox while the sandbox is awake. A sandbox
has the size that `runtime.harnesses` gives its harness, so the workers limit
how many turns run at once: see [Sandboxes](#sandboxes). A turn whose
session's sandbox is awake starts at once. Other turns wait in a queue, in
the order in which they were sent, and each leaves the queue as soon as a
worker takes its sandbox. When no worker has room, the sandbox that has been
idle the longest is put to sleep to make room; a sandbox whose turn waits
for a person's answer counts as idle, and one whose files are being read or
written does not. While every awake sandbox runs a turn that does not wait
for a person, or has its files read or written, the queue waits until one of
them is idle.

When the queue holds `runtime.maxQueuedTurns` turns, new messages are
refused. A turn that stays queued longer than
`runtime.maxQueueWaitSeconds` expires. A turn fails if it takes longer than
`runtime.maxStartupSeconds` to reach its harness after it leaves the queue,
or runs longer than `runtime.maxTurnSeconds`. See
[Configuration](../reference/configuration.md#runtime) for these values and
their defaults, and [Metrics](../reference/metrics.md) to watch the queue
and the turns.

## Sandboxes

The workers of Agent Substrate hold the sandboxes that are awake: those that
run a turn, and those of sessions used within the last
`sandboxes.idleSeconds`, unless another sandbox needs their room. A turn that
waits for a person's answer is idle too: its sandbox sleeps, as
[The life of a sandbox](./storage.md#the-life-of-a-sandbox) describes, and
wakes with the answer. Each worker has the room that
`workers.resources` gives it and holds the sandboxes whose limits fit in it,
so `workers.replicas` and `workers.resources` limit how many sessions are
awake at once and the resources that they use. A sleeping sandbox takes no
room on a worker: its [snapshot](./storage.md#the-snapshot) is all that a
sleeping session costs. For more room, raise `workers.replicas`.

## Replicas

The Supervisors and the gateways of the object storage each run as many
replicas as `supervisor.replicas` and `substrate.store.replicas` say (the
gateways run only when the chart keeps the object storage in a volume), and
any replica can serve any request. A turn does not belong to one Supervisor: if
the Supervisor that follows it goes away, another continues the turn from
what was recorded.

The event log keeps the events of running turns. If it loses a turn's
events, as one that keeps its data in memory does when it restarts, the
Supervisor reads the turn's events from its runner again and records them,
so the turn continues with everything that the agent said and did. If the
turn's sandbox is gone as well, the turn fails with what the event log still
has.

Supervisors do not wait for turns when they stop, as when their Deployment
is scaled in or rolled out: another Supervisor continues the turns from what
was recorded. When a worker goes away, its sandboxes are put to sleep first,
and their turns continue on another worker.
