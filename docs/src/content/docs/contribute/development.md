---
title: Development environment
description: How to build and run Aviary from a checkout in a local cluster, and see your changes in it.
---

## What you need

You need the tools that the
[quick start](../start/quick-start.md#before-you-start) lists. Go runs in a
container, so the host needs no Go toolchain. `make lint`, `make test` and
`make test-harness` also need Rust, which rustup installs at the version in
`runner/rust-toolchain.toml`, and the documentation needs Node.js.

In a network that does not reach the public registries, see
[Mirrors](../operate/mirrors.md).

## The local cluster

```bash
make cluster-up images deploy cli
```

| Target | Does |
| --- | --- |
| `make cluster-up` | Creates the kind cluster `aviary`, unless it exists, with a registry for the harness and runner images. |
| `make build` | Builds the images: the Supervisor, the runner, the harnesses, the mock model server, and the Job that makes Substrate's keys. |
| `make images` | Builds the images and loads them into the cluster, and pushes the harness and runner images to its registry. It writes their digests to `.out/<cluster>-harnesses.yaml`. |
| `make deploy` | Installs the chart with `hack/kind/values.yaml` and the digests, and copies the gVisor releases into the chart's store. The API is then at http://localhost:8080. |
| `make cli` | Builds the `aviary` command for this machine as `.out/aviary`. |
| `make cluster-down` | Deletes the cluster, with its sessions and their sandboxes. |

After a change, `make images deploy` builds the images again and installs
them. The pods that run the Supervisor's image restart if the image changed,
and new sessions use a changed harness image or runner.
`make deploy VALUES=<file>` also installs the chart with a values file of
your own, or with several, separated by spaces. `CLUSTER=<name>` works on
another cluster than `aviary`.

`make chart` packages the chart as `.out/aviary-<version>.tgz`. The chart
installs Agent Substrate from its release's manifests: `make` downloads the
release's source, checks it against a pinned checksum, and renders the
manifests with the patches in `deploy/substrate`.

You can add more to the cluster:

| Target | Installs |
| --- | --- |
| `make grafana` | [Prometheus](https://prometheus.io), which scrapes the metrics of Aviary and Agent Substrate; [Loki](https://grafana.com/oss/loki/) and [Alloy](https://grafana.com/oss/alloy/), which collect their logs; and [Grafana](https://grafana.com) with the dashboards in `deploy/grafana`, at http://localhost:3000. |
| `make headlamp` | [Headlamp](https://headlamp.dev), a web UI for the cluster's resources, logs and events, at http://localhost:4466. |
| `make openbao` | [OpenBao](https://openbao.org) in dev mode, a secret store for the spaces, at `http://openbao.openbao.svc.cluster.local:8200` in the cluster, with its root token in the Secret `openbao-root` of the namespace `openbao`. |
| `make keycloak` | [Keycloak](https://www.keycloak.org), with a realm of test users, at http://keycloak.localhost:8081, and has the callers of the installed Aviary [sign in](../operate/sign-in.md) with its tokens. |

### Sign-in with the local Keycloak

`make keycloak` installs Aviary again with the values in
`hack/kind/keycloak-values.yaml`, after `make deploy`, which installs it
without sign-in. Each user's password is its name: alice administers the
installation, and in the space `default` bob is an editor and carol a member.
dave has no role. Give the `aviary` command a token:

```bash
curl -s http://keycloak.localhost:8081/realms/aviary/protocol/openid-connect/token \
  -d grant_type=password -d client_id=aviary -d username=bob -d password=bob |
  jq -r .access_token > .out/token
.out/aviary --token-file .out/token whoami
```

Tokens last an hour. The realm is in `hack/kind/keycloak.yaml`, and Keycloak
imports it each time it starts, with what changed since lost.

## Keep the data of the cluster

To have a new cluster continue with the data of the last one, set `DATA` to
a directory on your machine: in `.env`, a file at the root of the repository
that Git ignores, or on the command line of every `make`.

```bash
DATA=/home/me/aviary-data
```

`make cluster-up` then creates a cluster whose nodes keep their volumes
under `volumes` in that directory, each in `<namespace>/<claim>`: the
database, and the store with the sandboxes' snapshots. A new cluster created
with the same directory has the agents and sessions of the last one. The
event log is kept only in memory: a turn that is running when the cluster
stops does not continue. A cluster created without `DATA` cannot be given it
later, and the e2e cluster keeps nothing.

## The code

- **Generated code.** `make sqlc` generates the Go code of the database
  queries; `make lint` checks that it is up to date.
- **Style.** `make lint` runs `gofmt`, `go vet`, `cargo fmt` and `clippy`.
- **Comments** say why the code is as it is, the contract that it keeps, or
  what a setting does, in a sentence or two. They do not tell the history of
  the code.
