---
title: Sessions and storage
description: When a session sleeps, what its snapshot keeps, and where snapshots and the files of messages are kept.
---

A session keeps its harness's state and its agent's files in the home of its
sandbox, `/home`. The installation decides how long a sandbox stays awake,
where its snapshot is kept while it sleeps, and when it is deleted.

## The life of a sandbox

![What a session has while it is awake, asleep and ended, with the default settings](../../../assets/diagrams/sandbox-life.svg)

1. **Awake.** A session's first turn, or the first file written into its
   workspace, creates its sandbox: an actor of
   [Agent Substrate](https://github.com/agent-substrate/substrate) that runs
   the image of the agent's harness in gVisor, on a worker that has room for
   it.
2. **Asleep.** After `sandboxes.idleSeconds`, 300 by default, without a
   running turn and without a request for the files of its workspace, the
   session goes to sleep: a snapshot keeps the sandbox, and the sandbox
   leaves its worker. Its next turn, or the next request for its files,
   wakes it from the snapshot on a worker that has room. A turn that has
   waited as long for a person's answer sleeps as well, and the answer wakes
   it. A turn whose agent waits for an answer on a surface that it drew
   sleeps after 10 seconds, because a harness gives up on a call that it
   waits on for long while it is awake.
3. **Ended.** A session ends when a user ends it, when its agent is deleted,
   or `sandboxes.retentionSeconds` after its last message, which by default
   is never. Its sandbox is deleted with its snapshot, and its conversation
   stays readable.

With `sandboxes.idleSeconds` set to 0, a session sleeps only when another
sandbox needs its room or its worker goes away: see
[Configuration](../reference/configuration.md#sandboxes).
[Capacity and availability](./capacity.md#sandboxes) says which sandboxes
take room on the workers.

## The snapshot

A sleeping sandbox's snapshot keeps its processes and their memory, its
files and its home. When the sandbox wakes, the harness continues where it
was, and so does a turn that was running when the sandbox went to sleep.
Substrate keeps the memory only when it can, and may keep only the files,
as under memory pressure on the node: the sandbox then starts again with
its home, a turn that was running fails, and the next turn's harness
resumes the session.

The home is the actor's durable directory: it holds the harness's state, the
agent's files and what the agent installs with npm or pip. A snapshot takes
about as much space as the sandbox uses, not its limits, and is compressed
when it is uploaded.

The node where a snapshot is taken keeps it, and uploads it to the
[object storage](#the-object-storage) after
`substrate.snapshots.uploadDelay`, 5 minutes by default. Until
`substrate.snapshots.detachDelay`, 30 minutes by default, the sandbox wakes
on that node if a worker there has room. After that, or if none has, the
snapshot leaves the node, and the sandbox wakes from the object storage on
any worker that has room. So the nodes keep only the snapshots of sessions
that went to sleep recently, and the object storage keeps the uploaded
snapshots of all sessions that have not ended. When a sandbox's worker goes
away, as when its node is drained, a Supervisor first puts the sandbox to
sleep, and its snapshot is uploaded at once. A snapshot that is not
uploaded yet is lost if its node goes away. A sandbox that crashes, or
whose snapshot is lost, goes back to its last snapshot in the object
storage, and a turn that it was running fails.

A sandbox keeps the template that it was created with, so a change to a
harness's image or resources applies to new sessions.

## The object storage

The object storage keeps the snapshots of sleeping sandboxes and the files
that messages carry, under `atespaces/` and `attachments/` of its location.
A file is uploaded before the message that carries it, and is kept until its
session ends; a file that no message carries is deleted after an hour. A
Supervisor gives a message's files to the runner of the session's sandbox
before the message's turn starts, and clients read them back through the
API.

By default the chart keeps the objects in a volume in the release namespace,
behind an S3 gateway of its own, the
[Versity S3 Gateway](https://github.com/versity/versitygw): each object is a
file under `buckets/aviary/` of the volume. The gateways keep no state
outside the volume, so any of them can serve any request. The volume can be
any volume of the cluster, set under `substrate.store.volume`:

- By default, a volume of the cluster's default storage class that one node
  mounts. The gateways all run on that node.
- With `substrate.store.volume.accessMode: ReadWriteMany`, a volume that many
  nodes mount at once, such as a network file system. The gateways run on
  any node.
- With `substrate.store.volume.existingClaim`, a claim of your own, such as
  one for a directory on a node.

Only Substrate's API server, atelet and the Supervisors reach the gateways.
Uninstalling the chart keeps the claim that the chart created. Its storage
class and access mode cannot be changed afterwards. To move the objects to
another volume, copy the volume's files as they are, and name that volume's
claim in `substrate.store.volume.existingClaim`.

`substrate.objectStorage.location` keeps the objects in an S3 bucket
instead, such as one in Amazon S3, through the S3 API that
`substrate.objectStorage` describes. Substrate's API server, atelet and the
Supervisors then read, write, list and delete the objects under that
location, with its access key or with the identity of their service
accounts. A bucket that a CSI driver mounts as a volume cannot be the
store's volume: such a mount does not support the renames and small files
of the gateway's own records.
