---
title: Storage
description: Where Aviary keeps its records, what is said in turns, and the snapshots of sleeping sessions.
---

## The database

PostgreSQL keeps the agents, model providers and MCP servers, the sessions,
and their turns: each turn's message, how it ran (its state, its times, why
it failed, and the token usage that its harness reported), and, once it has
ended, what the agent said and did in it. Where callers sign in, it also
keeps the name of each person who sends a message.
Substrate keeps its records in the same database, in a schema of its own.
See [Installation](./installation.md#your-own-database).

The keys of model providers and the header values of providers and MCP
servers are stored as they are given, in plain text, or encrypted if they
are given as secrets: see [Encryption keys](./installation.md#encryption-keys).
A value in a [space's secret store](./spaces.md#a-spaces-secret-store) is
stored by its key only.
Restrict who can read the database and its backups.

## The event log

Valkey or Redis carries the events of the turns that run: what the agent
says and does, and the requests for permission and their answers. Any
Supervisor appends to a turn's events and streams them to clients. When a
turn ends, its record goes to the database, and its events are deleted
`events.retentionSeconds` later, an hour by default.

The event log needs no persistence and no replicas. If it loses its data,
the turns that run take their events from their runners again. A turn whose
events it lost after the turn ended, before the record reached the database,
is recorded as incomplete.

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
