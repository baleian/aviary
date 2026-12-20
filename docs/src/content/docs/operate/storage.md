---
title: Storage
description: Where Aviary keeps its records, what is said in turns, the files of messages, and the snapshots of sleeping sessions.
---

PostgreSQL keeps the session history. The event log carries live updates.
Object storage holds snapshots and uploaded files.

## The database

Aviary saves agents, model providers, MCP servers and sessions in
PostgreSQL. It records messages, answers and output as each turn runs.
Substrate uses [a separate schema](./installation.md#your-own-database)
in the same database.

Provider keys and header values are stored in plain text, or encrypted if
they are given as secrets: see
[Encryption keys](./installation.md#encryption-keys). For a value in a
[space's secret store](./spaces.md#a-spaces-secret-store), only its key is
stored. Restrict who can read the database and its backups.

## The event log

All Supervisors share one event log. The chart runs a single Valkey in
memory. Replacing it interrupts the log and clears its contents. For
failover, use [an external Valkey or Redis](./installation.md#your-own-event-log-and-object-storage).
Restrict access to the log. It carries live output and holds
[encrypted user tokens](./sign-in.md#users-tokens) where enabled.

Size memory for active turns and recently ended turns. Each new entry extends the
[retention period](../reference/configuration.md#event-log) of the whole
stream. [Batching text](../reference/configuration.md#harnesses-and-sandboxes)
reduces the number of entries. Keep spare capacity and disable key eviction.
Eviction can drop turn leases, and a full log can reject writes.

If the log loses data, clients may need to
[reconnect](../reference/api/a2a.md#streams). Saved turns and accepted
answers remain in PostgreSQL. If the runner also loses its history,
recent output may be missing.

## Snapshots

![A sandbox is awake on a worker, sleeps as a snapshot on its node and then in object storage, and wakes on the next message](../../../assets/diagrams/sandbox-life.svg)

A session's sandbox keeps the harness's conversation and the agent's files
in its home directory, `/home`. When the session sleeps, Substrate takes a
snapshot of the sandbox: its processes, their memory and its files. The node
uploads the snapshot to the object storage after
`substrate.snapshots.uploadDelay`, and drops its own copy after
`substrate.snapshots.detachDelay`. A session wakes from the node's copy when
a worker on that node has room, and from the object storage otherwise.

The object storage is an S3 bucket at `objectStorage.location`, or by
default the chart's store: an S3 gateway that keeps objects as files on a
volume. On a disk, the store runs on one node; on a network file system with
`accessMode: ReadWriteMany`, on any node. Uninstalling the chart keeps the
volume's claim.

## Files of messages

The files that clients [upload](../reference/api/files.md) for messages are
in the object storage: under the snapshots' location at
`aviary/spaces/<space>/files/<file>`, or below `objectStorage.files.location`
if it is set, such as in another bucket or below another prefix of the same
bucket. A file that no message names is deleted after
`limits.unnamedFileSeconds`.

## When sessions end

A session ends when a client ends it, when its agent is deleted, or, if
`sandbox.retentionSeconds` is set, when it has taken no message for that
long. Its sandbox is deleted. The sandbox's snapshot, with the agent's
memory and the files, stays in the object storage of snapshots for
`sandbox.snapshotRetentionSeconds`, 30 days by default, while the session
can be forked. Then it is deleted, and cannot be recovered. A deleted
agent's sessions keep no snapshot. The session's record and its turns stay
in the database, and the files of its messages in the object storage.

When a client [deletes the record](../reference/api/sessions.md), the same
database transaction removes the session, its turns and file records and
queues their external resources for deletion. The Supervisor starts deleting
the files, sandbox and snapshot after the commit. If storage is unavailable
or the Supervisor stops, any Supervisor can finish the work. The client
does not need to repeat the request.
