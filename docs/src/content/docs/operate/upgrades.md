---
title: Upgrades and rollbacks
description: How a release migrates the database, and how to go back to an earlier release.
---

Use a separate installation for development builds. Start with an empty
Aviary schema, a fresh event log and new sandboxes. Do not restore
snapshots from incompatible builds.

For compatible releases, run `helm upgrade`. The chart applies database
migrations before the new Supervisors start.

If the migrations fail with `start with an empty Aviary schema`, the release
cannot use the database: an earlier build made it. Helm refuses values that
the chart no longer has, so remove them first.

## How the migrations run

`aviary-supervisor migrate` applies the migrations that the database does
not have yet. Every Supervisor pod and the state metrics pod run it in a
container before they start, and wait for the database to take connections
for up to five minutes. Two that run at once take turns: the migrations hold
a lock in the database. If the migrations fail, the new pods do not start,
and those of the previous release keep running.

Supervisors do not change the schema. When it starts, a Supervisor checks
that:

- the schema is at least as new as the Supervisor needs, and
- the Supervisor is at least as new as the schema allows: the table
  `schema_floor` holds the oldest schema version that a Supervisor may be
  built for.

If either check fails, the Supervisor does not start. This lets Supervisors
of two releases run on one database: during a rollout, after a rollback, and
in a blue-green deployment. On a schema newer than the release,
`aviary-supervisor migrate` changes nothing, and fails if the floor excludes
the release.

## Rolling back

**To the previous release:** roll back with `helm rollback`, or install the
older chart over the newer one. The schema stays as it is, and the older
Supervisors run on it. Nothing is lost.

**Further back:** the same, as long as the floor allows it. If it does not,
the older release's pods do not start, and the running ones stay.

**Undoing a schema change:** `aviary-supervisor migrate <version>` migrates
the schema to that version, forward or back. Migrating back drops what the
newer migrations added, with its data. It needs the image of the newer
release, which has those migrations. Use the last migration number of the
target release.

```bash
url=$(kubectl --namespace aviary-system get secret aviary-database --output jsonpath='{.data.aviary}' | base64 --decode)
kubectl --namespace aviary-system run aviary-migrate --rm --attach --restart=Never \
  --labels=app.kubernetes.io/name=aviary,app.kubernetes.io/component=state-metrics \
  --image=<image of the newer release> --env=AVIARY_DATABASE_URL="$url" -- migrate <target version>
```

The labels let the pod reach the chart's database. First stop the Supervisors
that need a newer version than the target.

[Database migrations](../contribute/database-migrations.md) has the rules
that keep a migration safe for the release before it.

## Agent Substrate

The chart installs the Substrate release that it was built with, and an
upgrade of the chart upgrades Substrate with it. Sessions keep their
sandboxes across an upgrade, as Substrate keeps its records and snapshots.
