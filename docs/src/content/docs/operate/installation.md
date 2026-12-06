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

The chart installs Substrate's control plane in `ate-system`, the workers in
`aviary-runtime`, and Aviary in the release namespace. It reads nothing from
the cluster, so a GitOps tool such as Argo CD can apply it as Helm does. It
also installs Substrate's CRDs, so a tool that validates every resource
before applying any must skip that check for the resources that use them.

The chart refuses unknown values, so a misspelled key does not go
unnoticed. [Configuration](../reference/configuration.md) lists them all.

## What it runs

| Part | What it is |
| --- | --- |
| The Supervisors | The API, and what runs the turns. `supervisor.replicas` of them. |
| The state metrics | One pod that serves the installation's state metrics from the database. |
| PostgreSQL | One database for Substrate and Aviary, unless `database.external` names yours. |
| Valkey | The event log, unless `events.external` names yours. |
| The store | An S3 gateway that keeps the snapshots of sleeping sandboxes and the sessions' conversations on a volume, unless `objectStorage.location` names a bucket. |
| Agent Substrate | Its API server, controller, router, egress gateway, identity server, and `atelet` on every node. |
| The workers | `workers.replicas` pods that hold the awake sandboxes. |

The chart's PostgreSQL and Valkey are for evaluation: they use fixed
passwords, guarded only by network policies. Use your own for anything else.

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

## Values to start from

A values file for an installation that uses its own database, event log and
bucket, signs callers in, and keeps secrets encrypted:

```yaml
supervisor:
  image: registry.example.com/aviary-supervisor:0.1.0
  replicas: 2
  url: https://aviary.example.com
database:
  external:
    secret: aviary-database
events:
  external:
    secret: aviary-events
objectStorage:
  location: s3://example-bucket/aviary/
  region: eu-west-1
substrate:
  kubernetesIssuer: https://oidc.eks.eu-west-1.amazonaws.com/id/EXAMPLE
  serviceAccountAnnotations:
    eks.amazonaws.com/role-arn: arn:aws:iam::123456789012:role/aviary-snapshots
  keys:
    image: registry.example.com/aviary-substrate-keys:0.1.0
encryption:
  secret: aviary-encryption
  key: k1
auth:
  issuers:
    - url: https://idp.example.com/realms/company
      audiences: [aviary]
  admins:
    - claim: groups
      values: [aviary-admins]
egress:
  allowedHosts:
    - https://registry.npmjs.org
    - https://pypi.org
    - https://files.pythonhosted.org
harnesses:
  opencode:
    image: registry.example.com/aviary-harness-opencode@sha256:…
runner:
  image: registry.example.com/aviary-runner@sha256:…
workers:
  replicas: 4
```

The sections below describe each part: the Secrets that it names, the
database, the event log and the bucket, the encryption key and the images.
[Sign-in](./sign-in.md) and [Network and egress](./egress.md) describe
`auth` and `egress`.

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

The Supervisors keep their tables in the schema named after their user, which
PostgreSQL's default search path selects. They use `LISTEN` to hear each
other's changes, which a pooler in transaction mode, such as PgBouncer's,
does not support: connect them directly, or through a pooler in session
mode.

## Your own event log and object storage

`events.external` names a Valkey or Redis of yours, by a URL such as
`valkeys://user:password@valkey.example.com:6379` (`valkeys` and `rediss`
use TLS). The event log needs no persistence: see
[Storage](./storage.md#the-event-log).

`objectStorage.location` names an S3 bucket, such as `s3://bucket/aviary/`,
for the snapshots and, under `aviary/`, the sessions' conversations.
Substrate and the Supervisors reach it with the access key of
`objectStorage.secret`, which then has to be in both `ate-system` and the
release namespace, or with the identity of their service accounts, to which
`substrate.serviceAccountAnnotations` and
`supervisor.serviceAccountAnnotations` can give a role.

`objectStorage.conversations` names a bucket of their own for the
conversations, such as one with Object Lock, which the snapshots cannot
share since they are deleted with their sessions. See
[Storage](./storage.md#conversations).

## Encryption keys

The API accepts [secrets](../reference/api/registry.md#values), such as
provider keys, only if the installation has an encryption key. The keys are
the entries of a Secret in the release's namespace, each 32 random bytes in
base64:

```bash
kubectl create secret generic aviary-encryption --namespace aviary-system \
  --from-literal=k1="$(openssl rand -base64 32)"
```

```yaml
encryption:
  secret: aviary-encryption
  key: k1
```

`encryption.key` names the entry that encrypts new secrets. To rotate, add an
entry, wait about a minute for the Supervisors to see it, and name it in
`encryption.key`. Keep the old entries: secrets encrypted with them open only
with them. Back up the Secret with the database: without it, the stored
secrets cannot be read.

## Images

`make build` builds the images of this repository. Push them to a registry
that your cluster pulls from, and name them in your values, each harness and
the runner by digest:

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

Substrate pulls sandbox images itself, from a registry that it reaches
without credentials, or with the kubelet image credential provider that
`substrate.atelet.imageCredentialProvider` names. To run another harness,
see [Harness images](./harness-images.md). If your network does not reach
the public registries, see [Mirrors](./mirrors.md).

## Reaching the API

The chart exposes the API as the Service `aviary-supervisor` on port 80, and
adds no Ingress. **Without [sign-in](./sign-in.md), the API authenticates
no one**: whoever reaches it can register, change and delete agents, and
talk to them. The `aviary` command reaches it through
`kubectl port-forward`. Before you open it to others, have callers sign in,
or put something in front of it that authenticates them, such as an API
gateway. Set `supervisor.url` to the address at which clients reach it,
which the agents' cards name.
