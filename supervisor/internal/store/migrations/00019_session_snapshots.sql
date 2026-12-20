-- +goose Up
set local lock_timeout = '5s';

-- The snapshot of an ended session's sandbox, kept after the sandbox is
-- deleted, from which the session can be forked: the ID of the tag that
-- holds it, and until when it is kept.
alter table sessions
    add column snapshot text,
    add column snapshot_until timestamptz;

-- For deleting the snapshots that are no longer kept.
create index sessions_snapshot_until on sessions (snapshot_until) where snapshot is not null;

-- +goose Down
set local lock_timeout = '5s';

drop index sessions_snapshot_until;
alter table sessions drop column snapshot, drop column snapshot_until;
