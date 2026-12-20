---
title: Observability
description: Where to find an installation's metrics, logs and the egress log.
---

Use [Prometheus metrics](../reference/metrics.md) to monitor the
installation and the Supervisor logs to investigate individual turns.

## Metrics

For Agent Substrate, scrape `/metrics` on the `prometheus` or `metrics`
port of each component in `ate-system`.

The Grafana dashboard in `deploy/grafana/aviary.json` charts Aviary's
metrics: the queue, turns by state and reason, latencies, approvals, tokens,
sandboxes, and the Supervisors' runtime. The dashboard in
`deploy/grafana/substrate.json` charts Substrate's: its workers and their
placement, actors and their snapshots, the store, the router and the egress
gateway. Both can be imported into any Grafana with a Prometheus data
source.

In the local cluster, `make grafana` installs
[Prometheus](https://prometheus.io), which scrapes Aviary and Substrate,
[Loki](https://grafana.com/oss/loki/) with
[Alloy](https://grafana.com/oss/alloy/), which collect the logs of their
pods, and [Grafana](https://grafana.com) with both dashboards, at
http://localhost:3000.

## Quarantine alert

Alert when a session is [blocked by an unconfirmed stop](./troubleshooting.md#a-session-is-quarantined).
With [state metrics](../reference/metrics.md#state) enabled, use this
expression for a single installation.

```promql
sum(aviary_turns{state="quarantined"}) > 0
```

If you monitor several installations, filter by namespace.

## The egress log

Substrate's egress gateway logs every connection and request that leaves a
sandbox, and the Supervisors log the requests of people's commands: see
[The log](./egress.md#the-log). The Aviary dashboard shows both in tables,
from a Loki data source whose lines carry the pod's `app` label and the
`container` name, as Alloy labels them in the local cluster.

## Logs

The Supervisors log JSON lines on their standard output: failed turns and
why, sandboxes that sleep, are lost or are deleted, the values that they
give the egress gateway, and the commands that people run in sandboxes, with
their requests.

## The cluster

In the local cluster, `make headlamp` installs
[Headlamp](https://headlamp.dev), a web UI for the cluster's resources, logs
and events, at http://localhost:4466.
