---
title: Installation
description: What a cluster needs to run Aviary, and how to install its Helm chart with Agent Substrate.
---

Aviary is installed with one Helm chart, `deploy/charts/aviary`, which also
installs [Agent Substrate](https://github.com/agent-substrate/substrate)
release v1.0.1. The [quick start](../start/quick-start.md) installs it in a
local cluster with `make`; this page describes what the chart needs in a
cluster of your own. Aviary has been tested only on a local cluster: see
[Limitations](../start/overview.md#limitations).

## The chart

`make chart` packages the chart as `.out/aviary-<version>.tgz`. It builds
part of the chart from the Substrate release's manifests, which it
downloads and checks against a pinned checksum: Substrate's control plane,
its CRDs and its database setup script. Install the package with your values:

```bash
helm upgrade --install aviary .out/aviary-0.1.0.tgz --namespace aviary-system --create-namespace \
  --values my-values.yaml --wait --timeout 10m
```

The chart installs Substrate's control plane in `ate-system` and the worker
pool in `aviary-runtime`, and Aviary's own parts in the release namespace.
It renders the same output for the same values and reads nothing from the
cluster, so a GitOps tool can apply it as Helm does. Some of its resources
use Substrate's CRDs, which the chart includes: a tool that validates every
resource before it applies any must skip that check for the resources whose
CRDs it applies in the same run.

The chart refuses values that it does not know, so that a misspelled key
does not go unnoticed. [Configuration](../reference/configuration.md) lists
them all.

## What it runs

| Part | What it is |
| --- | --- |
| The Supervisors | The API and what runs the turns, `supervisor.replicas` of them. Before a Supervisor starts, a container of its pod migrates the database's schema. They follow the [Space](./spaces.md) resources of the release's namespace, which they may only read and report the status of. |
| The state metrics | One pod that serves the installation's state metrics from the database. |
| PostgreSQL | One database for Substrate and Aviary, unless `database.external` names yours. |
| Valkey | The event log, unless `events.external` names yours. |
| The store | An S3 gateway that keeps the snapshots of sleeping sandboxes on a volume, unless `objectStorage.location` names a bucket. |
| Agent Substrate | Its API server, controller, router, egress gateway, identity server, and `atelet` on every node. |
| The workers | `workers.replicas` pods that hold the awake sandboxes. |

The chart's PostgreSQL and Valkey are for evaluation: their users have
fixed passwords, which network policies guard by admitting only the pods
that use them. Use your own for anything else.

## What the cluster needs

- **Kubernetes with pod certificates and cluster trust bundles.** Substrate
  issues certificates to its components and the Supervisors as pod
  certificates, and publishes its authorities as cluster trust bundles. The
  local cluster turns on the feature gates `ClusterTrustBundle`,
  `ClusterTrustBundleProjection` and `PodCertificateRequest`.
- **Trusted nodes.** `atelet` runs as root on every node, and the workers run
  the sandboxes in gVisor as root with added capabilities.
- **Network policies** that the cluster's network plugin enforces: the
  chart and Substrate restrict what reaches their parts with them.
- **The service account token issuer**, in `substrate.kubernetesIssuer`.
  Substrate's API checks the Supervisors' tokens against it. On EKS, it is
  the cluster's OpenID Connect issuer.
- **The gVisor releases.** `atelet` downloads them from the public bucket
  `gs://gvisor`, or from the object storage: see
  [Mirrors](./mirrors.md#the-releases-of-gvisor).

## Your own database

`database.external` connects Aviary and Substrate to a PostgreSQL of yours,
13 or later. Each has its own users and schema in the same database. Prepare
the database once with the two scripts in the chart package's `files/`, as
a user that may create roles:

```bash
psql --set=ON_ERROR_STOP=1 \
  --set=substrate_schema=substrate \
  --set=substrate_owner_role=substrate_owner --set=substrate_owner_user=substrate_owner_user \
  --set=substrate_owner_password=… \
  --set=substrate_readwrite_role=substrate_readwrite --set=substrate_readwrite_user=substrate_readwrite_user \
  --set=substrate_readwrite_password=… \
  --file=files/substrate-setup.sql
```

```bash
psql --set=ON_ERROR_STOP=1 --set=aviary_user=aviary --set=aviary_password=… --file=files/aviary-setup.sql
```

Then give the chart the three connection strings, as values or in a Secret
of yours in both `ate-system` and the release namespace, under the keys
`substrateOwner`, `substrateReadWrite` and `aviary`:

```yaml
database:
  external:
    secret: aviary-database
```

The Supervisors keep their tables in the schema named as their user, which
PostgreSQL's default search path selects. Each Supervisor keeps a connection
that listens for the changes of the others, with `LISTEN`, which a pooler in
transaction mode, such as PgBouncer's, does not carry: connect them directly,
or through a pooler in session mode.

## Your own event log and object storage

`events.external` names a Valkey or Redis of yours, by a URL such as
`valkeys://user:password@valkey.example.com:6379` (`valkeys` and `rediss`
use TLS). The event log needs no persistence: Supervisors take the events
of running turns from the runners again if it loses them.

`objectStorage.location` names an S3 bucket, such as `s3://bucket/aviary/`,
for the snapshots. Substrate reaches it with the access key of
`objectStorage.secret`, or with the identity of its service accounts, to
which `substrate.serviceAccountAnnotations` can give a role. See
[Storage](./storage.md#snapshots).

## Encryption keys

The API takes a model provider's key and the values of headers as
[secrets](../reference/api/registry.md#values), which the Supervisors encrypt
before they store them, only if the installation has an encryption key. The
keys are the entries of a Secret in the release's namespace, each 32 random
bytes in base64:

```bash
kubectl create secret generic aviary-encryption --namespace aviary-system \
  --from-literal=k1="$(openssl rand -base64 32)"
```

```yaml
encryption:
  secret: aviary-encryption
  key: k1
```

`encryption.key` names the entry that encrypts new secrets. To change keys,
add an entry, wait for the Supervisors to see it, about a minute, and name
it in `encryption.key`. Keep the entries before it: the secrets that they
encrypted open only with them. Back the Secret up with the database: without
it, the secrets in the database do not open.

The chart does not make the Secret, so that a release that is rendered
again, as Argo CD does, keeps its keys.

## Images

The cluster pulls the images that the values name: `supervisor.image`,
`workers.image`, `substrate.keys.image`, the release's images at
`substrate.images.registry`, the chart's PostgreSQL, Valkey and store unless
you bring your own, the `image` of each harness, and `runner.image`.
Substrate pulls the images of a sandbox itself, by digest: from a registry
that it reaches without credentials, or with the kubelet's image credential
provider that `substrate.atelet.imageCredentialProvider` names.

`make build` builds the images of this repository: the Supervisor, the
runner, each harness as `aviary-harness-<name>:dev`, the image of
Substrate's key Job, and the mock model server of the tests. Push them to a
registry that your cluster pulls from, and name them in your values, each
harness and the runner by digest:

```yaml
supervisor:
  image: registry.example.com/aviary-supervisor:0.1.0
harnesses:
  opencode:
    image: registry.example.com/aviary-harness-opencode@sha256:…
runner:
  image: registry.example.com/aviary-runner@sha256:…
substrate:
  keys:
    image: registry.example.com/aviary-substrate-keys:0.1.0
```

To run a harness that this repository does not include, see
[Harness images](./harness-images.md). If your network does not reach the
public registries, see [Mirrors](./mirrors.md).

## Reaching the API

The chart exposes the API as the Service `aviary-supervisor` on port 80, and
adds no Ingress. **Without [sign-in](./sign-in.md), the API authenticates
no one**: whoever reaches it can register, change and delete agents, and
talk to them. Inside the cluster, reach it through `kubectl port-forward`,
as the `aviary` command does. Before you open it to others, have callers
sign in, or put something in front of it that authenticates them, such as
an API gateway or an authenticating proxy, and set `supervisor.url` to the
address at which clients reach it, which the agents' cards name. See
[Building on the core](./building-on-the-core.md#authentication).

Sandboxes reach the API through the egress gateway when the allowed hosts
let them, as the default `http://*` does. Narrow
[the allowed hosts](./egress.md#allowed-hosts) if agents must not call it.
