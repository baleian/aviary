---
title: Upgrades and rollbacks
description: How a release migrates the database, and how to go back to an earlier release.
---

Install a new release of Aviary over the current one with `helm upgrade`.
The database schema changes through migrations, which the release applies
before its Supervisors start.

## How the migrations run

`aviary-supervisor migrate` applies the migrations that the database does not
have yet. The Helm chart runs it as a Job before every install and upgrade.
If it fails, the install or upgrade stops there, and the Supervisors of the
previous release keep running.

Supervisors do not change the schema. At startup, a Supervisor checks that:

- the schema is at least as new as the Supervisor needs, and
- the Supervisor is at least as new as the schema allows. The `schema_floor`
  table holds the oldest schema version that a Supervisor may be built for.

If either check fails, the Supervisor does not start. This lets Supervisors of
two releases run on one database: during a rollout, after a rollback, and in a
blue-green deployment.

On a schema newer than the release, `aviary-supervisor migrate` changes
nothing, and fails if the floor excludes the release.

## Rolling back

**To the previous release:** roll back the release with `helm rollback`, or
install the older chart over the newer one with `helm upgrade` or a GitOps
tool. The schema stays as it is: `helm rollback` does not run the migration
Job, and the older release's Job leaves the newer schema alone. The older
Supervisor runs on it. Nothing is lost.

**Further back:** the same, as long as the floor allows it. If it does not,
the older release's migration Job fails, or, after `helm rollback`, the older
Supervisor reports this at startup and does not start. Either way, the
running Supervisors stay.

**Undoing a schema change:** `aviary-supervisor migrate <version>` migrates
the schema to that version, forward or back. Migrating back runs the Down
parts of the migrations, which drop what the migrations added, with its data.
It needs the image of the newer release, which contains those Down parts. For
example, to go back to version 2:

```sh
url=$(kubectl --namespace aviary-system get secret aviary-database \
  --output jsonpath='{.data.uri}' | base64 --decode)
kubectl --namespace aviary-system run aviary-migrate --rm --attach --restart=Never \
  --image=<image of the newer release> --env=AVIARY_DATABASE_URL="$url" -- migrate 2
```

First stop the Supervisors that need a newer version than the target.
Otherwise they keep running on the older schema until a query fails.

[Database migrations](../contribute/database-migrations.md) has the rules
that keep a migration safe for the release before it.
