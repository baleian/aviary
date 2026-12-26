---
title: Configuration
description: The values of the Helm chart.
---

The chart's values are in `deploy/charts/aviary/values.yaml`, with comments.
The chart refuses a key that it does not know. Every value of a number of
seconds or bytes is a whole number.

## Supervisor

| Value | Default | |
| --- | --- | --- |
| `supervisor.image` | `aviary-supervisor:dev` | The Supervisor's image. |
| `supervisor.replicas` | `1` | Number of Supervisors. See [Capacity](../operate/capacity.md#the-supervisors) for handoff. |
| `supervisor.podAnnotations` | `{}` | Annotations of the Supervisors' pods. |
| `supervisor.resources` | 100m CPU and 128Mi requested, 1Gi limit | The resources of a Supervisor's container, and of the container that migrates the database before it starts. |
| `supervisor.url` | `""` | The address at which clients reach the API, such as `https://aviary.example.com`, which the agents' cards name. Empty: a card names the address of the request for it. |
| `supervisor.serviceAccountAnnotations` | `{}` | Annotations of the Supervisors' service account, which reaches the object storage of files without a key: for example, an IRSA role. |
| `stateMetrics.enabled` | `true` | Whether a pod serves the installation's [state metrics](./metrics.md#state). |
| `stateMetrics.podAnnotations`, `stateMetrics.resources` | | Its annotations and resources. |

## Sign-in

| Value | Default | |
| --- | --- | --- |
| `auth.issuers` | `[]` | The identity providers whose tokens the API takes, each with its issuer's `url`, and optionally `audiences`, of which a token must name one, and `caBundle`, the certificates in PEM that sign the issuer's. Empty: callers do not sign in, and anyone who reaches the API may do everything. See [Sign-in](../operate/sign-in.md). |
| `auth.admins` | `[]` | Rules that grant the [administrator role](../operate/sign-in.md#roles). A rule matches when the token's `claim` contains one of its `values`. |
| `auth.nameClaim` | `preferred_username` | The claim that holds a caller's name, which is shown with the turns that they send. |
| `auth.userTokenHosts` | `[]` | The hosts of the model providers and MCP servers that may take the token of a turn's sender, as URLs whose paths are ignored, as `egress.allowedHosts` has them. See [Users' tokens](../operate/sign-in.md#users-tokens). |
| `auth.cli.issuer`, `auth.cli.clientId` | `""` | The public client with which `aviary login` signs people in: the `url` of one of `auth.issuers`, and the client's ID there. Empty: `aviary login` is refused. See [The aviary command](../operate/sign-in.md#the-aviary-command). |
| `auth.cli.scopes` | `[openid, offline_access]` | The scopes that `aviary login` asks for. |
| `spaces.default.editors`, `spaces.default.members` | `[]` | The editors and members of the space `default`, as rules like those of `auth.admins`. The [Space](../operate/spaces.md#who-uses-a-space) of another space names its own. |
| `spaces.default.secretProvider` | | The [secret store](../operate/spaces.md#a-spaces-secret-store) of the space `default`, as a Space declares one. |

## Encryption

| Value | Default | |
| --- | --- | --- |
| `encryption.secret` | `""` | A Secret in the release's namespace whose entries are the [encryption keys](../operate/installation.md#encryption-keys), each 32 random bytes in base64. Empty: the API takes no secrets, and values in plain text only. |
| `encryption.key` | `""` | The entry that encrypts new secrets. Required with `encryption.secret`. |

## Harnesses and sandboxes

| Value | Default | |
| --- | --- | --- |
| `harnesses` | `{}` | The harnesses that agents can use, by name, each with its `image` by digest, such as `registry.example.com/aviary-harness-opencode@sha256:…`, and optionally `resources`, which replace `sandbox.resources` for its sandboxes. Changes apply to new sessions. |
| `runner.image` | `""` | The runner's image, by digest. Every sandbox runs the runner from it. Required with harnesses. |
| `runner.batchMilliseconds` | `50` | Milliseconds to group text or thought fragments into one event. `0` sends each fragment as it arrives. |
| `sandbox.resources` | `limits: {cpu: "2", memory: 2Gi}` | The size of a sandbox on its worker, by its CPU and memory limits, both required. |
| `sandbox.idleSeconds` | `300` | Seconds before an idle sandbox can sleep, including time waiting for approval. `0` disables idle sleep. A sandbox can still sleep to free worker capacity or while waiting on a [surface](./api/a2a.md#surfaces). |
| `sandbox.retentionSeconds` | `0` | Seconds of inactivity before a session ends and its sandbox is deleted. The period starts when the session opens and resets with each new message. Background work does not extend it. `0` disables expiration. |

## Egress

| Value | Default | |
| --- | --- | --- |
| `egress.allowedHosts` | `["https://*", "http://*"]` | The hosts that every sandbox may reach besides its agent's model provider and the MCP servers of the agent's space, as URLs whose paths are ignored. See [Allowed hosts](../operate/egress.md#allowed-hosts). |
| `egress.allowAnyHttpPort` | `false` | Lets every sandbox reach any host over plain HTTP at any port, besides `egress.allowedHosts`. See [Allowed hosts](../operate/egress.md#allowed-hosts). |
| `egress.localhost` | `""` | A host name that sandboxes reach in place of `localhost` or a loopback address in the URL of a model provider or an MCP server. Empty: such URLs are refused. |

## Workers

| Value | Default | |
| --- | --- | --- |
| `workers.replicas` | `2` | The number of workers that hold the awake sandboxes, in `aviary-runtime`. |
| `workers.image` | Substrate's `ateworker-gvisor` of the release | The workers' image. |
| `workers.resources` | `limits: {cpu: "8", memory: 16Gi}` | A worker's resources, in which its sandboxes fit by their limits. |

The room on the workers limits how many sessions are at work at once.
Each sender can use a [part of it](#per-sender-limits).

## Limits

| Value | Default | |
| --- | --- | --- |
| `limits.maxActiveSessionsPerSender` | `10` | Sessions of one signed-in sender that can be [at work](#per-sender-limits) at once. `0`: no limit. |
| `limits.maxQueuedTurns` | `500` | Queued turns across all Supervisors. `0`: no limit. |
| `limits.maxQueuedTurnsPerSender` | `100` | Queued turns of [one signed-in sender](#per-sender-limits). `0`: no limit. |
| `limits.maxQueueWaitSeconds` | `3600` | Seconds a turn may wait in the queue before it expires, from its message or from when the turns before it in its session ended. `0`: no limit. |
| `limits.maxStartupSeconds` | `120` | Seconds a turn may take, after it leaves the queue, to reach its harness, including waking its sandbox and pulling the harness image. Waking the sandbox later, such as for an approval, may take as long, and at least 30 seconds. `0`: no limit. |
| `limits.maxTurnSeconds` | `1800` | Seconds from dispatch, including startup and excluding time waiting for a person. Overlapping waits count once. The turn is then [stopped](./api/sessions.md#how-a-turn-stops) and fails with `timed_out`. `0`: no limit. |
| `limits.maxStallSeconds` | `3600` | Seconds a turn may go [without progress](./api/sessions.md#turns-without-progress). The turn is then stopped and fails with `stalled`. `0`: no limit. |
| `limits.maxMessageBytes` | `8388608` | Bytes of a request that sends an agent a message, with the files and pictures in it. |
| `limits.maxFileBytes` | `536870912` | Bytes of a file that a client uploads for a message to name. |
| `limits.unnamedFileSeconds` | `86400` | Seconds that a file that no message names is kept. |
| `limits.maxAgentDepth` | `3` | Agents that a chain of agents calling each other over A2A may hold below the session that a client opened. `0`: no agent opens a session. |

### Turn output

A turn can generate up to 32,768 events or 32 MiB, whichever it reaches
first. This includes event names, JSON data and room to close open requests
and report the outcome. Sustained bursts slow down. If the output does
not fit, or the harness sends more than 64 MiB in one message, the turn fails
with `output_limit`. Check the recorded work before asking the agent to
continue.

What [background work](./api/sessions.md#background-work) reports counts
toward a second allowance of the same size for the turn that started it.
What commands print and long results of tools, such as images, can take
three quarters of it. The work then goes on, but later output and long
results are not kept. Have the agent send long logs to a file, and ask it
again for an image that is missing. Once the rest is used up too, the
session loses its background work.

### Calls between agents

Agents can begin any number of tasks for one request, but only 64 at a
time can be unfinished. A task that begins another can go on like that for
64 tasks in a row. Aviary rejects a call beyond either limit with
[`delegation_limit`](./api/a2a.md#errors).

An agent can wait for a task unless every place on the workers that the
task could use would then be held by something that does not end by itself,
such as other waiting turns. Aviary rejects such a call with
[`delegation_deadlock`](./api/a2a.md#errors).

### Per-sender limits

Where callers [sign in](../operate/sign-in.md), Aviary tells senders apart
by token issuer and subject, and counts across Supervisors, agents and
spaces. [Calls between agents](../operate/sign-in.md#clients) count toward
the original sender. Turns that find the sender's places taken wait in the
queue.

A session is at work while a turn runs, while [background
work](./api/sessions.md#background-work) goes on, and while its sender has
a terminal, a command or a file transfer open. It counts once. A session
that waits for an approval stops counting when its sandbox sleeps.

A sender with a limit also leaves some room for others: one place on the
workers, and one place per 64 of the shared queue, rounded up. On workers
with 8 places, a sender can have 7 sessions at work. With the limit at `0`,
a sender can use everything.

Aviary counts the places by the largest sandbox that fits on each active
worker. A free place may still be too small for a particular harness.

### Storage per sender

These limits count like the [other per-sender limits](#per-sender-limits),
except that without sign-in all callers share one allowance. `0` disables a
limit.

| Value | Default | What counts |
| --- | --- | --- |
| `limits.storageActionsPerMinute` | `1024` | One action per new turn or file upload. |
| `limits.storageBytesPerMinute` | `1073741824` | Bytes of new messages and uploaded files. What agents write does not count. |
| `limits.maxRecordBytesPerSender` | `0` | Retained messages, output, requests, failures and file metadata. Includes 4 KiB per turn and 1 KiB per file for overhead. |
| `limits.maxFileBytesPerSender` | `0` | Retained file bytes, including pending uploads. |

Both rate limits allow a burst of one minute's worth of work. The
allowances refill continuously. Deleting data does not replenish them.
When the byte allowance is full, a single operation can exceed it.
Aviary deducts the excess from subsequent refills.

Ending a session keeps its record and attachments. To free space,
[delete the record](./api/sessions.md) after the session ends. Files
count until [storage cleanup](../operate/storage.md#when-sessions-end)
removes them, including unused uploads.

The limits on retained bytes measure logical sizes. An accepted task can still finish,
receive answers and recover if its output takes the sender over a limit.

## Database

| Value | Default | |
| --- | --- | --- |
| `database.external.secret` | `""` | A Secret with the connection strings of Substrate's owner and read-write users and of Aviary's user, under the keys `substrateOwner`, `substrateReadWrite` and `aviary`, in both `ate-system` and the release namespace. |
| `database.external.substrateOwner`, `substrateReadWrite`, `aviary` | `""` | The connection strings, of which the chart makes its Secrets when `secret` is empty. All three, or none. |
| `database.postgres.image` | `postgres:18.7` by digest | The chart's PostgreSQL, when `database.external` names none. |
| `database.postgres.resources` | `{}` | Its resources. |
| `database.postgres.volume.size`, `storageClass` | `10Gi`, the default class | Its volume. |

See [Your own database](../operate/installation.md#your-own-database).

## Event log

| Value | Default | |
| --- | --- | --- |
| `events.retentionSeconds` | `3600` | Seconds after the last new entry before a turn or session stream expires. Minimum `1`. Reads do not extend the period. |
| `events.external.secret` | `""` | A Secret in the release namespace with the URL of a Valkey or Redis under the key `uri`. |
| `events.external.uri` | `""` | The URL, such as `valkeys://user:password@host:6379`, of which the chart makes its Secret when `secret` is empty. |
| `events.valkey.image` | `valkey/valkey:9.1.3` by digest | The chart's Valkey, when `events.external` names none. |
| `events.valkey.resources` | 256Mi memory requested, no limit | Size the pod for the [event log](../operate/storage.md#the-event-log). |

## Object storage

| Value | Default | |
| --- | --- | --- |
| `objectStorage.location` | `""` | The S3 location of the snapshots, such as `s3://bucket/` or `s3://bucket/prefix/`. Empty: the chart's store. |
| `objectStorage.region` | `us-east-1` | Its region. |
| `objectStorage.endpoint` | `""` | The endpoint of a store other than Amazon S3, such as `http://s3.example.com:9000`. |
| `objectStorage.pathStyle` | `false` | Whether to address buckets in the path, as many stores other than Amazon S3 need. |
| `objectStorage.secret` | `""` | A Secret in `ate-system` with an access key under `accessKeyId` and `secretAccessKey`, and in the release namespace too unless `objectStorage.files.location` is set. |
| `objectStorage.accessKeyId`, `secretAccessKey` | `""` | The access key, of which the chart makes its Secrets when `secret` is empty. Without either, Substrate and the Supervisors use their service accounts' identity. |
| `objectStorage.files.location` | `""` | The S3 location of the files that clients upload for messages, such as another bucket or another prefix of the same bucket. Empty: the snapshots' storage, under `aviary/`. |
| `objectStorage.files.region`, `endpoint`, `pathStyle` | `us-east-1`, `""`, `false` | As those of the snapshots' storage. |
| `objectStorage.files.secret` | `""` | A Secret in the release namespace with the access key of the files' storage under `accessKeyId` and `secretAccessKey`. |
| `objectStorage.files.accessKeyId`, `secretAccessKey` | `""` | The access key, of which the chart makes its Secret when `secret` is empty. Without either, the Supervisors use their service account's identity. |
| `objectStorage.store.image`, `replicas`, `resources` | versitygw, `1`, `{}` | The chart's store: an S3 gateway that keeps each object as a file on its volume. |
| `objectStorage.store.volume.size`, `storageClass` | `30Gi`, the default class | The store's volume. |
| `objectStorage.store.volume.accessMode` | `ReadWriteOnce` | `ReadWriteOnce`: the store's replicas run on the node that mounts the volume. `ReadWriteMany`: on any node. |
| `objectStorage.store.volume.existingClaim` | `""` | A claim in the release namespace to use instead of the one that the chart makes. |

## Agent Substrate

| Value | Default | |
| --- | --- | --- |
| `substrate.atespace` | `aviary` | The atespace that holds the sandboxes and their templates. |
| `substrate.images.registry`, `tag`, `digests` | `ghcr.io/agent-substrate/substrate`, `v1.0.1`, the release's | The release's images, each by its digest, which stays the same in a mirror. |
| `substrate.kubernetesIssuer` | `https://kubernetes.default.svc.cluster.local` | The issuer of the cluster's service account tokens, against which Substrate's API checks the Supervisors'. On EKS, the cluster's OpenID Connect issuer. |
| `substrate.snapshots.uploadDelay` | `5m` | How long after it is taken a snapshot is uploaded to the object storage. At most `detachDelay`. |
| `substrate.snapshots.detachDelay` | `30m` | How long after it is taken a snapshot leaves its node. |
| `substrate.gvisor.location` | `gs://gvisor` | Where atelet downloads the gVisor releases: see [Mirrors](../operate/mirrors.md#the-releases-of-gvisor). |
| `substrate.serviceAccountAnnotations` | `{}` | Annotations of the service accounts of Substrate's API server and atelet, which move the snapshots: for example, an IRSA role. |
| `substrate.atelet.imageCredentialProvider.binDir`, `config` | `""` | The nodes' kubelet image credential provider, with which atelet pulls sandbox images from a registry that needs credentials. |
| `substrate.atelet.localhostRegistry` | `""` | For a local cluster: the registry that serves the images that sandboxes name at `localhost`. |
| `substrate.telemetry` | Metrics to scrape, no traces | The OpenTelemetry environment of Substrate's components. |
| `substrate.keys.image` | `aviary-substrate-keys:dev` | The image of the Job that creates Substrate's signing keys and certificate authorities that do not exist yet. |
