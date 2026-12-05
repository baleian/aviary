---
title: Observability
description: Where to find an installation's metrics, logs and the egress log.
---

## Metrics

The Supervisor pods and the state metrics pod serve Prometheus metrics:
[Metrics](../reference/metrics.md) lists them and where to scrape them.
Agent Substrate's components in `ate-system` serve their own metrics at
`/metrics`, on the container port named `prometheus` or `metrics`: 9090 for
the API server, atelet, the router and the egress gateway, and 8080 for the
controller.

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

## The egress log

Substrate's egress gateway logs every connection and request that leaves a
sandbox, with the turn, session, agent, space and user that it is for: see
[The log](./egress.md#the-log). The Aviary dashboard shows these lines in a
table. It reads them from a Loki data source whose lines carry the `app`
label of their pod and the name of their `container`, as Alloy labels them
in the local cluster.

## Logs

The Supervisors log JSON lines on their standard output: turns that fail
and why, sandboxes that are put to sleep, lost or deleted, and the values
that they give the egress gateway. A turn's token usage is what its harness
reports, not a measurement.

## The cluster

In the local cluster, `make headlamp` installs
[Headlamp](https://headlamp.dev), a web UI for the cluster's resources, logs
and events, at http://localhost:4466.
