---
title: Contributing
description: Where each part of Aviary is in the repository, and where to begin.
---

This section is for people who change Aviary. It assumes you have read
[How it works](../start/how-it-works.md).

## The repository

| Path | Contents |
| --- | --- |
| `api/v1/` | The requests and responses of the API under `/v1`, as Go types that the Supervisor, the CLI and the tests share. |
| `supervisor/` | The Supervisor, in Go. The main packages: `internal/api` serves `/v1` and A2A, `internal/driver` queues and runs turns, `internal/sandbox` talks to Agent Substrate and runners, `internal/store` keeps records in PostgreSQL, and `internal/gateway` answers the egress gateway. |
| `cli/` | The `aviary` command, in Go. |
| `runner/` | The runner, in Rust. |
| `images/` | The images: the Supervisor, the runner, the harnesses, the mock model server, and the Job that makes Substrate's keys. |
| `deploy/charts/aviary/` | The Helm chart, which also installs Agent Substrate. |
| `deploy/substrate/` | How `make` turns the Substrate release's manifests into a part of the chart. |
| `deploy/grafana/` | Grafana dashboards for the metrics of Aviary and Agent Substrate. |
| `hack/kind/` | The local cluster. |
| `test/` | The tests of the chart, of the documentation and of all parts together (the e2e), and the mock model server. The tests of the Supervisor, the CLI and the runner are next to their code. |
| `docs/` | This documentation site. |
| `app/` | The app, a web UI for an installation, in TypeScript with React. It uses only the API, and nothing else in the repository depends on it. |

One Go module, `aviary`, at the repository's root, holds the Supervisor, the
CLI and the Go tests.

## Where to begin

- [Development environment](./development.md): build and run Aviary from a
  checkout, and see your changes in it.
- [Testing](./testing.md): what each level of tests checks, how to run
  them, and where a new test goes.
- [Database migrations](./database-migrations.md): the rules for changing
  the schema.
- [Documentation](./documentation.md): how these pages are written and
  built.

To run a harness that this repository does not include, see
[Harness images](../operate/harness-images.md).
