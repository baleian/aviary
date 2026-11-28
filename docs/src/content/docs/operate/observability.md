---
title: Observability
description: Where to find an installation's metrics, logs and turn records.
---

## Metrics

The Supervisor pods and the state metrics pod serve Prometheus metrics on
port 9092 at `/metrics`. [Metrics](../reference/metrics.md) lists them.
Agent Substrate's components in `ate-system` serve their own metrics at
`/metrics`, on the container port named `prometheus` or `metrics`: 9090 for
the API server, atelet, the router and the egress gateway, and 8080 for the
controller. The release's `docs/metrics/registry/metrics.yaml` describes
them.

The Grafana dashboard in `deploy/grafana/aviary.json` charts Aviary's
metrics, and can be imported into any Grafana with a Prometheus data source.
The dashboard in `deploy/grafana/substrate.json` charts the metrics of Agent
Substrate: its workers and their placement, actors and their snapshots, the
store, the resources of the sandboxes, the nodes' caches, the router and the
egress gateway, and the calls between them. In the local cluster,
`make grafana` installs [Prometheus](https://prometheus.io), which scrapes
the metrics of Aviary and Substrate, [Loki](https://grafana.com/oss/loki/)
with [Alloy](https://grafana.com/oss/alloy/), which collects the logs of
their pods, and [Grafana](https://grafana.com) with both dashboards, at
http://localhost:3000.

## Requests that leave the sandboxes

Substrate's egress gateway logs every connection that a sandbox opens and
every request that the gateway reads, with the turn, session, agent, project
and user that it is for, and a Supervisor logs every secret that it gives
the gateway: see [The log](./egress.md#the-log). The Aviary dashboard shows
the gateway's lines in a table. It reads them from a Loki data source whose
lines carry the `app` label of their pod and the name of their `container`,
as Alloy labels them in the local cluster.

## Turns

A turn's record keeps what the agent said and did, and how the turn ended:
see [Turn records](../reference/api/turns.md#turn-records). A turn's token
usage is what its harness reports, not a measurement.

## The cluster

In the local cluster, `make headlamp` installs
[Headlamp](https://headlamp.dev), a web UI for the cluster's resources, logs
and events, at http://localhost:4466.
