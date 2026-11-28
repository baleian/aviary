---
title: Contributing
description: Where each part of Aviary is in the repository, and the parts that are made to be extended.
---

This section is for people who change Aviary. It assumes you have read
[How it works](../start/how-it-works.md).

## The repository

| Path | Contents |
| --- | --- |
| `supervisor/` | The Supervisor, in Go: the API, the queue, the session sandboxes on Agent Substrate and their runners, the event streams, and the answers to the egress gateway: the secrets, and whom each connection and request is for. The plugin interfaces and the plugins are in `store/`, `events/`, `secret/` and `identity/`, and `plugins.go` lists the plugins in the build. |
| `runner/` | The runner, in Rust. |
| `web/` | The web UI, in TypeScript with React. |
| `images/` | The images: the Supervisor, the runner, the harnesses, the web UI, the mock model server, and the Job that makes Substrate's keys. |
| `deploy/charts/aviary/` | The Helm chart. |
| `deploy/charts/substrate/` | The Agent Substrate chart that the Helm chart depends on. `make` builds it from the manifests of the Substrate release. |
| `deploy/grafana/` | Grafana dashboards for the metrics of Aviary and Agent Substrate. |
| `hack/kind/` | The local cluster. |
| `test/` | The tests of the chart, the documentation, the web UI's server and all components together (the e2e), the mock model server, and a Supervisor build with its own plugins. The tests of the Supervisor, the runner and the web UI are next to their code. |
| `docs/` | This documentation site. |

## Where to begin

- [Development environment](./development.md): run Aviary from a checkout,
  and see your changes in it.
- [Testing](./testing.md): what each level of tests checks, how to run
  them, and where a new test goes.
- [Database migrations](./database-migrations.md): the rules for changing
  the schema.
- [Documentation](./documentation.md): how these pages are written and
  built.

## Extending Aviary

Two parts can be replaced without changing the rest:

- **Harnesses.** A harness image packages an agent program for Aviary. The
  runner talks to the harness over the Agent Client Protocol, so the runner
  does not depend on which harness it runs.
  [Harness images](../operate/harness-images.md) describes what an image
  must provide and how to test it.
- **Plugins.** The Supervisor reaches its database, its event log, the
  projects' secret stores and the identity provider through interfaces, and
  a plugin implements one of them for a product.
  [Plugins](../operate/plugins.md#writing-a-plugin) describes how to write
  one, and the test suites it must pass.
