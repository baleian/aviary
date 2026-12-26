---
title: Metrics
description: The Prometheus metrics of the Supervisors and of the installation's state, and where to scrape them.
---

Aviary exposes metrics for individual Supervisors and for the installation.

## Where to scrape

Select pods by `app.kubernetes.io/component`. Scrape `/metrics` on port
9092 (`metrics`) on each selected pod.

Sum [turn metrics](#turns) across `supervisor` pods. The `state-metrics`
pod reads [installation state](#state) from the database at each scrape.
Enable or disable it with [`stateMetrics.enabled`](./configuration.md#supervisor).

Each Supervisor also serves Go runtime and process metrics.

## Turns

| Metric | Type | Labels | |
| --- | --- | --- | --- |
| `aviary_turn_queue_length` | Histogram | | Number of queued turns when a turn is accepted, including that turn. |
| `aviary_messages_refused_total` | Counter | `reason` | Messages refused with [`queue_full`, `sender_queue_full`, `delegation_limit`, `delegation_deadlock`, `storage_rate` or `storage_full`](./api/a2a.md#errors). |
| `aviary_turns_followed` | Gauge | `harness` | Turns that this Supervisor follows. |
| `aviary_turns_ended_total` | Counter | `harness`, `state`, `reason` | Turns that have ended, by state and, for failed turns, [reason](./extensions/activity/v1.md#the-turn-of-a-task). |
| `aviary_turn_queue_duration_seconds` | Histogram | `harness` | Time from a turn's message, or from when the turns before it in its session ended, until it left the queue. |
| `aviary_turn_startup_duration_seconds` | Histogram | `harness` | Time from a turn leaving the queue until its harness was ready for the message, waking the sandbox included. |
| `aviary_turn_run_duration_seconds` | Histogram | `harness`, `state` | Time from a turn's harness being ready until the turn ended. |
| `aviary_turn_recorded_events` | Histogram | `harness`, `state` | Runner events per ended turn with at least one recorded event. Includes hidden reports and repeated updates. Replays count once. |
| `aviary_turn_generated_bytes` | Histogram | `harness`, `state` | UTF-8 bytes in the names and JSON payloads of those events. Incomplete records cover only the saved portion. |
| `aviary_turn_tokens_total` | Counter | `harness`, `kind` | Tokens that turns used, as their harnesses report them: `input`, `output`, `thought`, `cached_read`, `cached_write`. Harnesses differ in what they count. |
| `aviary_approval_wait_seconds` | Histogram | `harness`, `outcome` | Seconds waiting for answers. Overlapping requests count once. The last request determines the option kind, `cancelled` or `other`. Surface answers count as `other`. |
| `aviary_sandboxes_crashed_total` | Counter | `reason` | Crashed sandboxes that went back to their last snapshot, with or without a turn running: [`out_of_memory`](../operate/troubleshooting.md#turns-fail-with-out_of_memory) or `other`. |

## Requests

| Metric | Type | Labels | |
| --- | --- | --- | --- |
| `aviary_open_connections` | Gauge | | Requests that this Supervisor [holds open](./api/overview.md#concurrent-requests): event streams, terminals, file transfers, calls that wait for their task and requests that wait for a sandbox. |
| `aviary_requests_refused_total` | Counter | | Requests refused with [`request_busy`](./api/overview.md#errors). |
| `aviary_database_wait_seconds_total` | Counter | | Time for which requests and the Supervisor's own work have waited for a [connection to the database](../operate/capacity.md#the-supervisors). |

## State

| Metric | Type | Labels | |
| --- | --- | --- | --- |
| `aviary_sandboxes` | Gauge | `state` | Sandboxes of sessions that have not ended: `awake`, `asleep` or `lost`. |
| `aviary_turns` | Gauge | `harness`, `state` | Unfinished turns by state. See the [quarantine alert](../operate/observability.md#quarantine-alert). |
| `aviary_turns_oldest_age_seconds` | Gauge | `harness`, `state` | Age of the oldest turn in the group, or zero if empty. Measured from submission for queued turns and from dispatch for all others. |

### Turn states

| `state` | Meaning |
| --- | --- |
| `queued` | Waiting for dispatch. |
| `starting` | Dispatched, waiting for the harness. |
| `running` | The harness has started the turn. |
| `awaiting_approval` | Waiting for an approval or an answer on a surface. |
| `quarantined` | The session is blocked because a stop is unconfirmed. |
