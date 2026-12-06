---
title: Capacity
description: How many sessions run at once, how turns wait for room, and the limits that bound a turn.
---

## Workers and sandboxes

The workers hold the awake sandboxes. A worker takes as many sandboxes as fit
in `workers.resources`, by each sandbox's CPU and memory limits:
`sandbox.resources`, or a harness's own `harnesses.<name>.resources`.
`workers.replicas` sets the number of workers, and so how many sessions run
at once. Sleeping sessions take no room, so there can be many more sessions
than that.

If a worker goes away, its sandboxes sleep, and their sessions wake on
another worker.

## Turns

A turn waits in the queue until the turns before it in its session have
ended and a worker has room for its sandbox. Turns get room in the order
they were sent. When no worker has room, the session that has been idle
longest is put to sleep; a session whose turn waits for a person counts as
idle.

The installation can bound:

- how many turns wait in the queue: beyond that, new messages are refused,
  and the client is told to retry later;
- how long a turn may wait in the queue before it expires;
- how long a turn may take to start, including waking its sandbox and
  pulling the harness image;
- how long a turn may run, not counting the time it waits for a person.

[Limits](../reference/configuration.md#limits) in the Configuration
reference has the name, default and constraints of each.

## Idle sessions

`sandbox.idleSeconds`, five minutes by default, is how long a session with
no running turn stays awake. A shorter time frees room sooner; a longer one
answers the next message sooner.

## The Supervisors

Any Supervisor serves any request and runs any turn, and a Supervisor that
goes away leaves its turns to the others. Run two or more
(`supervisor.replicas`) so that turns go on while one is replaced.

[Observability](./observability.md) shows how full the queue and the
workers are.
