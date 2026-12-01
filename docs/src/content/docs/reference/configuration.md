---
title: Configuration
description: The values of the Helm chart.
---

These are the values of the Helm chart in `deploy/charts/aviary`. Set them
in a values file of your own: with `--values` when you
[install](../operate/installation.md) the chart, or with
`make deploy VALUES=<file>` in the local cluster.

## Supervisor pods

| Value | Description |
| --- | --- |
| `supervisor.image` | The Supervisor's image, which the migration Job and the state metrics pod run as well. Default `aviary-supervisor:dev`, which `make build` builds. |
| `supervisor.replicas` | Number of Supervisor replicas. Any replica can serve any request. Default 1. |
| `supervisor.resources` | Resource requests and limits of the Supervisor pods and of the migration Job. |
| `supervisor.podAnnotations` | Annotations of the Supervisor pods. |

## Supervisor

| Value | Description |
| --- | --- |
| `supervisor.database.secretName`, `.secretKey` | The Secret in the release namespace that holds the database URL, and its key. The URL's scheme selects the [plugin](../operate/plugins.md). |
| `supervisor.events.secretName`, `.secretKey` | The Secret in the release namespace that holds the event log URL, and its key. The URL's scheme selects the [plugin](../operate/plugins.md). |
| `supervisor.encryption.secretName`, `.key` | The Secret with the keys that encrypt secrets, such as model provider API keys, before they are stored, and the entry that encrypts new secrets. Each entry is 32 random bytes in base64. To rotate, add an entry, name it in `key`, and keep the old entries. |
| `supervisor.secretStores.allowedHosts` | Hosts at which projects may register secret stores: `*` for any host, a host name for that host on the default HTTPS and HTTP ports, or a host name with a port. Empty, the default, disables secret stores. |
| `supervisor.secretStores.cacheSeconds` | Seconds for which a value read from a secret store is cached. Default 60. 0 reads the store every time a value is needed. |
| `supervisor.auth.provider` | The identity provider that authenticates API requests: its `kind`, and `settings` for a provider of that kind. If `kind` is empty, the default, requests are not authenticated. See [Authentication](../operate/authentication.md). |
| `supervisor.auth.admins`, `.users` | Groups of the identity provider whose members administer the installation, and groups whose members may use the API besides the administrators. Both are empty by default: with an identity provider, nobody is then an administrator, and every authenticated user may use the API. |
| `supervisor.serviceAccountAnnotations` | Annotations of the Supervisors' service account, such as the role that IRSA gives them. The Supervisors keep the files that messages carry in the [object storage](../operate/storage.md#the-object-storage). |
| `supervisor.allowedOrigins` | Origins whose pages may call the API from a browser, such as `https://aviary.example.com`. `*` allows every origin, and one `*` inside an origin matches any characters: `https://*.example.com` allows every host under `example.com`, at any depth. Empty by default: browsers then let only pages at the API's own address call it. |
| `supervisor.url` | The address at which clients reach the API, such as `https://aviary.example.com`, which the agents' [A2A](./api/a2a.md) cards name. Empty by default: a card then names the address of the request for it, which is not the clients' address behind a proxy that changes the host or ends TLS. |

## State metrics

| Value | Description |
| --- | --- |
| `stateMetrics.enabled`, `.resources`, `.podAnnotations` | Whether the installation serves its [state metrics](./metrics.md), and the resource requests and limits and the annotations of the pod that serves them. Enabled by default. |

## Agent Substrate

| Value | Description |
| --- | --- |
| `substrate.install` | Whether the chart installs [Agent Substrate](../operate/installation.md#agent-substrate) in `ate-system`. Default true. If false, Substrate must already be installed in the cluster for Aviary, and messages carry files only if `substrate.objectStorage.location` names the object storage, with `substrate.objectStorage.secret` as its key if it needs one. |
| `substrate.namespace` | The namespace of Substrate's control plane: the Supervisors reach its API and router, and only its egress gateway reaches the Supervisors' credentials port. Default `ate-system`. The chart installs Substrate only in `ate-system`, so another namespace needs `substrate.install: false`. |
| `substrate.atespace` | The atespace that holds the sandboxes and their templates. Default `aviary`. |
| `substrate.objectStorage.location` | The S3 location of the object storage, which keeps the snapshots of sleeping sandboxes and the files that messages carry, such as `s3://my-bucket/` or `s3://my-bucket/prefix/`. Without it, the chart's own store keeps them in a volume. See [Sessions and storage](../operate/storage.md#the-object-storage). |
| `substrate.snapshots.uploadDelay` | How long after a snapshot is taken it is uploaded to the object storage. Default `5m`. Both delays must be positive, and this one no longer than `detachDelay`, or atelet does not start. |
| `substrate.snapshots.detachDelay` | How long after a snapshot is taken it leaves its node. Until then, the sandbox wakes on that node if a worker there has room; afterwards, it wakes from the object storage. Default `30m`. |
| `substrate.store.volume.size`, `.storageClass`, `.accessMode`, `.existingClaim` | The volume of the object storage when `substrate.objectStorage.location` is not set, in the release namespace. By default 30Gi of the cluster's default storage class, `ReadWriteOnce`: one node mounts it, and the store's gateways all run on that node. With `ReadWriteMany`, they run on any node. The chart's claim is kept when the chart is uninstalled; `existingClaim` names a claim of your own to use instead. Storage with no limit of its own, such as a network file system, does not enforce the size. |
| `substrate.store.replicas`, `.resources`, `.image` | The store's gateways: their number (default 1), their resource requests and limits, and their image. |
| `substrate.objectStorage.region`, `.endpoint`, `.pathStyle` | The S3 API of `substrate.objectStorage.location`: its region, default `us-east-1`; the endpoint of a store other than Amazon S3; and whether bucket names go in the path, as many such stores need. |
| `substrate.objectStorage.secret` | A Secret with an access key for the location, under `accessKeyId` and `secretAccessKey`, in `ate-system` and in the release namespace. Without it, the chart makes one from `substrate.objectStorage.accessKeyId` and `.secretAccessKey`; without those, the API server, atelet and the Supervisors use the identity of their service accounts. |
| `substrate.serviceAccountAnnotations` | Annotations of the service accounts of the API server and of atelet, which move the snapshots, such as the role that IRSA gives them. |
| `substrate.database.secret` | A Secret in `ate-system` with the connection strings of the owner user and the read-write user of Substrate's PostgreSQL database, under `owner` and `readWrite`. Without it, the chart makes one from `substrate.database.owner` and `.readWrite`. `substrate.database.schema`, `.ownerRole` and `.readWriteRole` name the schema and the users' roles, as given to the release's setup script; the defaults are the release's default names. |
| `substrate.kubernetesIssuer` | The issuer of the cluster's service account tokens, against which Substrate checks its callers' tokens. Default `https://kubernetes.default.svc.cluster.local`, the issuer of a cluster made with kubeadm. |
| `substrate.images.registry` | The registry of the release's images, or a mirror of it that keeps their digests. Default `ghcr.io/agent-substrate/substrate`. |
| `substrate.gvisor.location` | Where atelet downloads the gVisor releases that the sandboxes run in, each at the path that it has under `gs://gvisor`. By default that public bucket; for a network that does not reach it, an S3 location in the object storage, such as `s3://my-bucket/gvisor`. See [Mirrors](../operate/mirrors.md#the-releases-of-gvisor). |
| `substrate.atelet.imageCredentialProvider.binDir`, `.config` | The kubelet image credential provider on the nodes, which atelet uses to pull sandbox images from a registry that needs credentials: the directory of its plugins and its configuration file. Without them, atelet pulls without credentials. |
| `substrate.telemetry` | The OpenTelemetry environment of Substrate's components. By default they serve their metrics to be scraped and send no traces. To use a collector, set `OTEL_EXPORTER_OTLP_ENDPOINT`, and `otlp` in `OTEL_TRACES_EXPORTER` and `OTEL_METRICS_EXPORTER`. The components read it when they start, so a change applies as they restart. |
| `substrate.keys.image` | The image of the Job that creates Substrate's signing keys and certificate authorities, each only once. Default `aviary-substrate-keys:dev`, which `make build` builds. |

## Workers

| Value | Description |
| --- | --- |
| `workers.replicas` | Number of workers, which hold the sandboxes while they are awake, in the namespace `aviary-runtime`. Default 2. |
| `workers.resources` | The room of each worker, as the limits of its pod: a worker holds the awake sandboxes whose limits fit in it, and a sandbox wakes on any worker that has room. Default 8 CPUs and 16Gi. See [Capacity](../operate/capacity.md). |
| `workers.image` | The image of Substrate's workers, by its digest. |

## Sandboxes

| Value | Description |
| --- | --- |
| `sandboxes.idleSeconds` | Seconds without a running turn, and without a request for the files of its workspace, after which a session is put to sleep: its sandbox leaves its worker, and a snapshot keeps it with its memory. The next turn, or the next request for its files, wakes it on a worker that has room, and what was running goes on. A turn that has waited this long for a person's answer also sleeps until the answer, and a turn whose agent waits for an answer on a surface that it drew sleeps after 10 seconds. Default 300. With 0, a session sleeps only when another sandbox needs its room or its worker goes away, and a harness may give up on a call that waits on a surface. |
| `sandboxes.allowedHosts` | Hosts that every sandbox may reach, besides its turn's model provider and MCP servers, as URLs: `https://*` for any host on the HTTPS port, `https://*.example.com` for the hosts one label below a domain, such as `api.example.com` but not `example.com` or `a.api.example.com`, and `http://packages.example.com:8080` for a host on a port. A path is ignored. Default `["https://*", "http://*"]`. See [Network and egress](../operate/egress.md). |
| `sandboxes.localhost` | A host name that the sandboxes and the Supervisors reach for a model provider or an MCP server whose URL is at `localhost` or a loopback address. Empty by default: such URLs are refused. An installation on one machine can name that machine here. |
| `sandboxes.retentionSeconds` | Seconds after its last message after which a session ends, once that turn has ended: its sandbox is deleted with its home, and its conversation stays readable. A session that ends this way has the `end_reason` `expired`. Default 0, which keeps the sandbox until the session is ended. |

## Runtime

| Value | Description |
| --- | --- |
| `runtime.maxQueuedTurns` | Maximum number of queued turns. A turn is queued until a worker has room for its session's sandbox. Beyond the limit, new messages are refused. Default 500. 0 means no limit. |
| `runtime.maxQueueWaitSeconds` | Seconds that a turn may stay queued before it expires. Default 120. 0 means no limit. |
| `runtime.maxStartupSeconds` | Seconds that a turn may take to reach its harness after it leaves the queue, including waking the sandbox on its worker and pulling the harness image onto the worker. A turn that takes longer fails. Default 120. 0 means no limit. |
| `runtime.maxTurnSeconds` | Seconds that a turn may run after it leaves the queue, not counting the time that it waits for a person's answer, during which its sandbox can sleep. A turn that runs longer fails, and what runs in its sandbox is stopped. Default 1800. Must be positive. |
| `runtime.maxToolOutputBytes` | Maximum bytes of a text in a tool call's input or output that turn events report. Longer text is truncated in the events; the agent gets all of it. Default 65536. 0 means no limit. A change applies to new sessions. |
| `runtime.maxAttachmentBytes`, `.maxAttachments` | Maximum bytes of a file that a message carries, and maximum number of files in one message. Default 67108864 (64 MiB) and 10. The size must be positive; with 0 files, messages carry none and uploads are refused. A proxy in front of the API must let request bodies of that size through. |
| `runtime.maxFileBytes` | Maximum bytes of a file written into a session's workspace through the API. Default 268435456 (256 MiB). Must be positive. The workspace is part of its sandbox's snapshots, which grow with it. A proxy in front of the API must let request bodies of that size through. |
| `runtime.maxMessageBytes` | Maximum bytes of a request that sends an agent a message [over A2A](./api/a2a.md). Default 16777216 (16 MiB). Must be positive. A Supervisor holds the whole request in memory. A proxy in front of the API must let request bodies of that size through. |
| `runtime.harnesses` | The harnesses that agents can use, by name, each with its image and the `resources` of its sandboxes. A name has at most 52 characters, only lowercase letters, digits and `-`, and starts with a letter or digit. Substrate takes an image only by its digest, as in `registry.example.com/aviary-harness-opencode@sha256:…`. Each harness needs CPU and memory limits, which are the size of its sandboxes on their worker. None by default. A change applies to new sessions. |
| `runtime.runner.image` | The runner's image, by its digest, as in `registry.example.com/aviary-runner@sha256:…`. Every sandbox runs the runner from it, so the harness images do not contain it. Required when there are harnesses. A change applies to new sessions. |
