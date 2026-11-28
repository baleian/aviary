---
title: Development environment
description: How to run Aviary from a checkout in a local cluster, and see your changes in it.
---

## What you need

You need Docker, [kind](https://kind.sigs.k8s.io), kubectl, Helm, jq, make,
curl, openssl and bash. Tested with kind 0.33, Helm 4.3 and Docker 29 on
Linux.

Go runs in a container, so the host needs no Go toolchain. `make lint`,
`make test` and `make test-harness` also need Rust, which rustup installs at
the version in `rust-toolchain.toml`, and Node.js, for `web/`, `docs/` and
the runner's A2UI bundle. They are tested with Node.js 26.

In a network that does not reach the public registries, see
[Mirrors](../operate/mirrors.md).

## The local cluster

```sh
make cluster-up        # create a kind cluster
make substrate         # prepare the cluster for Agent Substrate
make postgres valkey   # install a database and an event log
make images            # build the images and load them into the cluster
make deploy            # install Aviary and Agent Substrate with the Helm chart
```

`make deploy` serves the API at http://localhost:8080. For MySQL, run
`make mysql` instead of `make postgres`, and for Redis, `make redis` instead
of `make valkey`: `make deploy` fails unless the cluster has exactly one
database and one event log. The cluster runs Kubernetes 1.37.
`make cluster-down` deletes the cluster with its sandboxes and their
snapshots, unless the cluster [keeps its data](#keep-the-data-of-the-cluster).

The chart installs [Agent Substrate](../operate/installation.md#agent-substrate)
from the manifests of its release: `make` downloads the release's source and
renders the manifests with the patches in `deploy/charts/substrate/kustomize`.
In the local cluster, Substrate's object storage is a volume, and
`make deploy` copies into it the gVisor releases that the sandboxes run in.
`make substrate` installs what Substrate needs in the cluster: its own
PostgreSQL, with the users and the schema that the release's setup script
creates, and a registry. It writes the connection strings of that database
to `.out/<cluster>-substrate.yaml`. `make images` pushes the harness images
and the runner image to the registry, and writes their digests to
`.out/<cluster>-harnesses.yaml`. `make deploy` installs the chart with both
files.

After a change, `make images deploy` builds the images again and installs
them. The pods that run the Supervisor's image restart if the image changed,
and new sessions use a changed harness image or runner.
`make deploy VALUES=<file>` also installs the chart with a values file of
your own, or with several, separated by spaces.

You can add more to the cluster:

| Target | Installs |
| --- | --- |
| `make web` | The [web UI](../use/web-ui.md), built from `web/`, at http://localhost:8082. |
| `make keycloak` | Keycloak as the identity provider: see [Authentication](../operate/authentication.md#try-it-locally). |
| `make openbao`, `make vault` | A secret store: see [Secret stores](../use/secret-stores.md#try-it-locally). |
| `make grafana` | [Prometheus](https://prometheus.io), which scrapes the metrics of Aviary and Agent Substrate; [Loki](https://grafana.com/oss/loki/) and [Alloy](https://grafana.com/oss/alloy/), which collect their logs; and [Grafana](https://grafana.com) with the dashboards in `deploy/grafana`, at http://localhost:3000. |
| `make headlamp` | [Headlamp](https://headlamp.dev), a web UI for the cluster's resources, logs and events, at http://localhost:4466. |

## Keep the data of the cluster

To have a new cluster continue with the data of the last one, set `DATA` to
a directory on your machine: in `.env`, a file at the root of the repository
that Git ignores, or on the command line of every `make`.

```sh
DATA=/home/me/aviary-data
```

`make cluster-up` then creates a cluster whose nodes keep their volumes
under `volumes` in that directory, each in a directory named after its
claim: the database, and the object storage with the sandboxes' snapshots
and the files that messages carry. `make substrate`, `make postgres`,
`make mysql` and `make deploy` keep the database passwords and the
encryption key, which the data depends on, under `secrets`. A new cluster
created with the same directory has the projects, sessions and turns of the
last one. Whether a new Substrate installation continues the sandboxes of
the last one is untested.

The cluster keeps the directory of a deleted volume until you delete it. The
files belong to the containers' users, so deleting them may need root. The
event log is kept only in memory: a turn that is running when the cluster
stops does not continue. A cluster created without `DATA` cannot be given it
later, and the e2e cluster keeps nothing.

## The web UI

`make web-dev` serves the web UI from its source in `web/` at
http://localhost:5173, and shows a change as soon as you save the file.
`API` names the API that it uses: `make web-dev API=http://localhost:8080`
uses the local cluster's.

If the API authenticates its callers, set the OpenID Connect issuer and the
client that the web UI signs users in with, for example those of
`make keycloak`:

```sh
AVIARY_OIDC_ISSUER=http://keycloak.localhost:8081/realms/aviary \
AVIARY_OIDC_CLIENT_ID=aviary make web-dev API=http://localhost:8080
```

## Generated code

`make sqlc` generates the Go code for the SQL queries. Run it after you
change a query or a migration. `make lint` fails if the generated code is
out of date.

`npm --prefix web test -- -u catalogs` writes
`web/src/a2ui/agent-catalogs.json`, the A2UI catalog of the components that
agents draw surfaces with. It is generated from the web UI's components,
their descriptions and the instructions in `web/src/a2ui/documents.ts`. Run
it after you change any of them. The web tests fail if the file is out of
date.

The runner is built with that file and with the A2UI agent SDK, which
`runner/a2ui` bundles at the versions in its `package-lock.json`. The SDK
turns what agents write into A2UI and checks it. Building the bundle also
writes the skill `aviary-a2ui`, which teaches agents to draw: the SDK writes
it from the catalog, and `runner/a2ui/aviary.md` adds how to use `show`.
`make lint`, `make test-runner` and `make test-harness` build the bundle
first.

## Before you send a change

```sh
make lint          # formatters, linters and generated code
make test          # each component on its own, without a cluster
```

[Testing](./testing.md) describes these and the tests that take longer.
