---
title: Metrics
description: The Prometheus metrics of the Supervisors and of the installation's state, and where to scrape them.
---

## Where to scrape

| Pods | Port | Serves |
| --- | --- | --- |
| The Supervisors, `app.kubernetes.io/component=supervisor` | 9092, named `metrics` | The work of each Supervisor: [turns](#turns). Sum them over the Supervisors. |
| The state metrics, `app.kubernetes.io/component=state-metrics` | 9092, named `metrics` | The [state](#state) of the installation, which it reads from the database at every scrape. |

Both serve `/metrics`, on a port that the API does not share. The chart's
values `stateMetrics.enabled` turns the state metrics off.

## Turns

| Metric | Type | Labels | |
| --- | --- | --- | --- |
| `aviary_turn_queue_length` | Histogram | | Number of queued turns when a turn is accepted, including that turn. |
| `aviary_messages_refused_total` | Counter | `reason` | Messages that were not accepted as turns: `queue_full`. |
| `aviary_turns_followed` | Gauge | `harness` | Turns that this Supervisor follows. |
| `aviary_turns_ended_total` | Counter | `harness`, `state`, `reason` | Turns that have ended, by state and, for failed turns, [reason](./extensions/activity/v1.md#the-turn-of-a-task). |
| `aviary_turn_queue_duration_seconds` | Histogram | `harness` | Time from a turn's message, or from when the turns before it in its session ended, until it left the queue. |
| `aviary_turn_startup_duration_seconds` | Histogram | `harness` | Time from a turn leaving the queue until its harness was ready for the message, waking the sandbox included. |
| `aviary_turn_run_duration_seconds` | Histogram | `harness`, `state` | Time from a turn's harness being ready until the turn ended. |
| `aviary_turn_tokens_total` | Counter | `harness`, `kind` | Tokens that turns used, as their harnesses report them: `input`, `output`, `thought`, `cached_read`, `cached_write`. Harnesses differ in what they count. |
| `aviary_approval_wait_seconds` | Histogram | `harness`, `outcome` | Time that a turn waited for a person to answer its harness's requests. `outcome` is the kind of the option chosen for the request that the wait ended with, `cancelled` if it was cancelled before anyone answered, or `other`. |

## State

| Metric | Type | Labels | |
| --- | --- | --- | --- |
| `aviary_sandboxes` | Gauge | `state` | Sandboxes of sessions that have not ended: `awake`, `asleep` or `lost`. |
| `aviary_turns` | Gauge | `harness`, `state` | Turns that have not ended: `queued`, `starting` until the harness is ready, `running`, or `awaiting_approval`. |
| `aviary_turns_oldest_age_seconds` | Gauge | `harness`, `state` | Time since the oldest turn of a harness and state left the queue or, for a queued turn, since its message. 0 without such a turn. |

Every Supervisor also serves the Go runtime's and the process's metrics.
