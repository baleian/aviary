---
title: Storage
description: Where Aviary keeps its records, what is said in turns, and the snapshots of sleeping sessions.
---

## The database

PostgreSQL keeps the agents, model providers and MCP servers, the sessions,
and how each turn ran: its state, its times, why it failed, and the token
usage that its harness reported. It keeps nothing that is said in a turn.
Substrate keeps its records in the same database, in a schema of its own.
See [Installation](./installation.md#your-own-database).

The keys of model providers and the header values of providers and MCP
servers are stored as they are given, in plain text, or encrypted if they
are given as secrets: see [Encryption keys](./installation.md#encryption-keys).
A value in a [space's secret store](./spaces.md#a-spaces-secret-store) is
stored by its key only.
Restrict who can read the database and its backups.

## The event log

Valkey or Redis carries what is said in the turns that run: the message,
what the agent says and does, and the requests for permission and their
answers. Any Supervisor appends to a turn's events and streams them to
clients. A turn's events are deleted `events.retentionSeconds` after it ends,
an hour by default; until then, clients read the turn's answer and activity.

The event log needs no persistence and no replicas. If it loses its data,
the turns that run take their events from their runners again, and a queued
turn whose message is lost fails with the reason `message_lost`: the client
sends the message again.

## Snapshots

A session's sandbox keeps the harness's conversation and the agent's files
in its home directory, `/home`. When the session sleeps, Substrate takes a
snapshot of the sandbox: its processes, their memory and its files. The node
keeps the snapshot and uploads it to the object storage after
`substrate.snapshots.uploadDelay`; it leaves the node after
`substrate.snapshots.detachDelay`. A session wakes from the node's copy when
a worker on that node has room, and from the object storage otherwise.

The object storage is an S3 bucket at `objectStorage.location`, or by
default the chart's store: an S3 gateway that keeps each object as a file on
a volume, `objectStorage.store.volume`. The volume can be any kind: a disk,
which its gateways share on one node, or a network file system with
`accessMode: ReadWriteMany`, which they share on any node. Uninstalling the
chart keeps the volume's claim.

## When sessions end

A session ends when a client ends it, when its agent is deleted, or when it
has not taken a message for `sandbox.retentionSeconds`, if that is set. Its
sandbox is deleted with its snapshot and files, which cannot be recovered.
The session's record and its turns stay in the database.
