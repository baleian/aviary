---
title: Storage
description: Where Aviary keeps its records, what is said in turns, and the snapshots of sleeping sessions.
---

## The database

PostgreSQL keeps the agents, model providers, MCP servers, sessions and
turns: each turn's message, how it ran, and, once it has ended, a preview
of what was said and done in it, with each text cut to
`database.previewBytes`, 2 KiB by default. The turn's
[original](#conversations) has the rest, which clients read when they ask
for the turn whole. Substrate keeps its records in the same database, in a
schema of its own. See [Installation](./installation.md#your-own-database).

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

The event log needs no persistence and no replicas. If it loses its data,
running turns take their events from their runners again.

## Conversations

When a turn ends, the object storage keeps its original: the message that
began it and every event of the turn, also the parts of a tool's output
that the turn's record does not keep. Each turn is one gzipped JSON object
under the storage's location, at
`aviary/spaces/<space>/sessions/<session>/turns/<turn>.json.gz`, which a
lifecycle rule can move to a cheaper storage class by its space or its age.
A long string in a tool's event, such as a command's output, is kept as
soon as the event arrives, under `.../turns/<turn>/values/`, so that
clients read it whole while the turn runs.

The files of messages are there too, at
`aviary/spaces/<space>/files/<file>`: those that clients upload for a
message to name, and those that messages carry in a part of their own. A
file that no message names is deleted after `limits.unnamedFileSeconds`.

`objectStorage.conversations` keeps them in a bucket of their own, where
Object Lock can keep them from being changed or deleted. A turn's record is
written to the database only after its original: while the object storage
cannot be reached, the event log keeps the events of the turns that end.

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
volume, which holds the conversations too. On a disk, the store runs on one node; on a network file system with
`accessMode: ReadWriteMany`, on any node. Uninstalling the chart keeps the
volume's claim.

## When sessions end

A session ends when a client ends it, when its agent is deleted, or, if
`sandbox.retentionSeconds` is set, when it has taken no message for that
long. Its sandbox is deleted with its snapshot and files, which cannot be
recovered. The session's record and its turns stay in the database, and the
originals of its turns in the object storage.
