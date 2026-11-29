---
title: Installation
description: What a cluster needs to run Aviary, and how to install its Helm chart.
---

Aviary is installed with the Helm chart in `deploy/charts/aviary`. The
[quick start](../start/quick-start.md) installs it in a local cluster with
`make`; this page describes what the chart needs in a cluster of your own.
Aviary has been tested only on a local cluster: see
[Limitations](../start/overview.md#limitations).

## What the cluster needs

- **A database and an event log.** The chart does not install them.
  [Plugins](./plugins.md#tested-products) lists the tested products and
  versions.
- **What [Agent Substrate](#agent-substrate) needs.** The chart installs
  Substrate to run the sandboxes. Substrate needs a PostgreSQL database, and
  nodes and a Kubernetes version that it can run on.
- **Storage for the object storage**, which holds the snapshots of sleeping
  sandboxes and the files that messages carry: a volume by default, or an S3
  bucket. See [Sessions and storage](./storage.md#the-object-storage).

## Agent Substrate

[Agent Substrate](https://github.com/agent-substrate/substrate) runs each
session's sandbox as an actor on the workers of a pool that the chart
creates. The chart installs Substrate's control plane in the `ate-system`
namespace from the manifests of Substrate release v1.0.1, configured by the
values under `substrate` (see
[Configuration](../reference/configuration.md#agent-substrate)). Substrate
needs:

- **A PostgreSQL database.** Substrate's API server keeps its records in a
  schema of its own, with an owner user and a read-write user. The release's
  script `pkg/postgressetup/setup.sql` creates the users, their roles and the
  schema; `psql` variables set their names and passwords. The chart reads
  their connection strings from a Secret in `ate-system`, under the keys
  `owner` and `readWrite`.
- **Object storage** for the snapshots of sleeping sandboxes, which also
  holds the files that messages carry: see
  [Sessions and storage](./storage.md#the-object-storage). By default the
  chart keeps them in a volume behind an S3 gateway of its own. With
  `substrate.objectStorage.location` they are kept in an S3 bucket. The
  API server, atelet (Substrate's agent on each node) and the Supervisors
  reach the bucket with an access key or with the identity of their service
  accounts, to which `substrate.serviceAccountAnnotations` and
  `supervisor.serviceAccountAnnotations` can give a role.
- **The cluster's service account token issuer**, in
  `substrate.kubernetesIssuer`. Substrate's API checks the Supervisors'
  tokens against it. On EKS, it is the cluster's OpenID Connect issuer.
- **Nodes and a Kubernetes version that it can run on.** atelet runs as root
  on every node, and the workers run the sandboxes in gVisor as root with
  added capabilities, so the nodes must be trusted. Kubernetes must support
  pod certificates and cluster trust bundles. Substrate's documentation has the
  details. atelet downloads the gVisor releases from the public bucket
  `gs://gvisor`, or from the object storage: see
  [Mirrors](./mirrors.md#the-releases-of-gvisor).
- **The image `substrate.keys.image`** of the Job that creates Substrate's
  signing keys and certificate authorities, each only if it does not exist
  yet. The image holds `kubectl-ate` of the release; `make build` builds it
  as `aviary-substrate-keys:dev`.

The chart renders the same output for the same values and does not read the
cluster, so a GitOps tool can apply it as well as Helm. Some of its resources
use Substrate's CRDs, which the chart includes. A tool that validates every
resource before it applies any must skip that check for the resources whose
CRDs it applies in the same run.

With `substrate.install: false`, the chart leaves Substrate out. Use it in a
cluster where Substrate is already installed for Aviary, with `<namespace>`
the release namespace:

- the Supervisors are its credential provider `aviary.io`, at
  `aviary-supervisor.<namespace>.svc:50051`;
- its egress gateway's configuration has what
  `deploy/charts/substrate/templates/_attribution.tpl` adds to it, so that
  the gateway's log is as [The log](./egress.md#the-log) describes;
- its router lets in
  `spiffe://cluster.local/ns/<namespace>/sa/aviary-supervisor`;
- the service account `aviary-supervisor` is an owner of every atespace.

## Images

A cluster of your own pulls the images that these chart values name:
`supervisor.image`, `workers.image`, `substrate.keys.image`, the images of
the Substrate release at `substrate.images.registry`, `substrate.store.image`
unless `substrate.objectStorage.location` is set, the `image` of each
harness in `runtime.harnesses`, and `runtime.runner.image`. Substrate pulls
the images of a sandbox itself, by digest: from a registry that it reaches
without credentials, or with the kubelet's image credential provider that
`substrate.atelet.imageCredentialProvider` names.

`make build` builds the images of this repository: the Supervisor as
`aviary-supervisor:dev`, the runner as `aviary-runner:dev`, each harness as
`aviary-harness-<name>:dev`, and the image of Substrate's key Job as
`aviary-substrate-keys:dev`. Push them to a registry that your cluster pulls
from and name them in your values, each harness and the runner by digest.
If your network does not reach the public registries, see
[Mirrors](./mirrors.md).

To run a harness that this repository does not include, see
[Harness images](./harness-images.md). To connect Aviary to a database, an
event log, a secret store or an identity provider that it has no plugin for,
see [Plugins](./plugins.md).

## Secrets

Before you install the chart, create the release namespace with the label
`ate.dev/api-access=true`, which Substrate's network policy requires of the
pods that reach its API, and three Secrets in it:

| Secret | Default name | Contents |
| --- | --- | --- |
| The database | `aviary-database` | The database URL, under the key `uri`. Its scheme selects the [plugin](./plugins.md), such as `postgresql://…` or `mysql://…`. |
| The event log | `aviary-events` | The event log URL, under the key `uri`. Its scheme selects the [plugin](./plugins.md), such as `valkey://…` or `redis://…`, and `valkeys://…` or `rediss://…` with TLS. |
| The encryption keys | `aviary-encryption` | The keys that encrypt secrets, such as model provider API keys, before they are stored. Each entry is 32 random bytes in base64. `supervisor.encryption.key` names the entry that encrypts new secrets, `k1` by default. A secret that was encrypted with a key cannot be decrypted without it. |

```sh
kubectl create namespace aviary-system
kubectl label namespace aviary-system ate.dev/api-access=true
kubectl --namespace aviary-system create secret generic aviary-database \
  --from-literal=uri='postgresql://aviary:...@postgres.example.com:5432/aviary'
kubectl --namespace aviary-system create secret generic aviary-events \
  --from-literal=uri='valkey://default:...@valkey.example.com:6379'
kubectl --namespace aviary-system create secret generic aviary-encryption \
  --from-literal=k1="$(openssl rand -base64 32)"
```

The names and the keys are chart values: see
[Configuration](../reference/configuration.md#supervisor).

Substrate reads its own Secrets in `ate-system`: its database connection
strings from `substrate.database.secret` and, if it uses a bucket of
`substrate.objectStorage.location`, the bucket's access key from
`substrate.objectStorage.secret`. The Supervisors read the access key from a
Secret of the same name in the release namespace. If these names are empty,
the chart creates the Secrets from the connection strings and the key in
your values.

## Installing

```sh
make chart
helm upgrade --install aviary .out/aviary-0.1.0.tgz \
  --namespace aviary-system --values my-values.yaml --wait --timeout 10m
```

`make chart` packages the chart together with Substrate's, which it builds
from the source of the Substrate release. The chart migrates the database
before every install and upgrade: see
[Upgrades and rollbacks](./upgrades.md). The sandbox workers run as
Substrate pods in the `aviary-runtime` namespace, which the chart creates.

## Exposing the API

The Supervisors serve the API on port 80 of the `aviary-supervisor` Service
in the release namespace. Whatever exposes it outside the cluster must not
buffer responses, which include event streams, and must accept uploaded
files: request bodies of up to `runtime.maxAttachmentBytes` and
`runtime.maxFileBytes`.

## Next steps

- [Configuration](../reference/configuration.md): the chart values.
- [Authentication](./authentication.md): who may call the API.
- [Network and egress](./egress.md): what the sandboxes can reach.
- [Sessions and storage](./storage.md): when sessions sleep, and where
  their files are kept.
- [Capacity and availability](./capacity.md): how many sandboxes the
  workers hold.
- [Web UI](./web-ui.md): installing the web UI, which the chart does not
  include.
- [Observability](./observability.md): metrics and logs.
