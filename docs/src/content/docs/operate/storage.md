---
title: Storage
description: Where Aviary keeps its records, what is said in turns, the files of messages, and the snapshots of sleeping sessions.
---

## The database

PostgreSQL keeps the agents, model providers, MCP servers, sessions and
turns: each turn's message, how it ran, and, once it has ended, what the
agent said and did in it. Substrate keeps its records in the same database,
in a schema of its own. See
[Installation](./installation.md#your-own-database).

Provider keys and header values are stored in plain text, or encrypted if
they are given as secrets: see
[Encryption keys](./installation.md#encryption-keys). For a value in a
[space's secret store](./spaces.md#a-spaces-secret-store), only its key is
stored. Restrict who can read the database and its backups.

## The event log

Valkey or Redis carries the events of running turns: what the agent says
and does, and requests for permission and their answers. Any Supervisor can
append to a turn's events and stream them to clients. When a turn ends, its
record goes to the database, and its events are deleted
`events.retentionSeconds` later, an hour by default.

An agent's text arrives a token at a time, and each piece is an event. To
write fewer events, set `runner.batchMilliseconds`: the runner then reports
the text that arrives within that time as one event.

The event log needs no persistence and no replicas. If it loses its data,
running turns take their events from their runners again.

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
