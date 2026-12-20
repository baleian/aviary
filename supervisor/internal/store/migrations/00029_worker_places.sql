-- +goose Up
set local lock_timeout = '5s';

-- Keep the two dispatch orders independent, including across restarts.
alter table turns add column dispatched_awake boolean;
create index turns_last_dispatch on turns (sender_issuer, sender_subject, dispatched_awake, dispatched_at desc)
    where dispatched_awake is not null;

-- Temporary uses only. A fork does not have a session row yet. Each
-- workspace has its own lease, even if it shares a sandbox with a turn.
create table worker_places (
    token uuid primary key,
    issuer text not null,
    subject text not null,
    session_id uuid not null,
    turn_id uuid unique references turns (id) on delete cascade,
    workspace_uid text,
    expires_at timestamptz not null,
    check (turn_id is null or workspace_uid is null)
);
create index worker_places_expiry on worker_places (expires_at);
create index worker_places_workspace on worker_places (session_id, workspace_uid, expires_at) where workspace_uid is not null;
create index worker_places_sender on worker_places (issuer, subject);

-- +goose Down
set local lock_timeout = '5s';

drop table worker_places;
drop index turns_last_dispatch;
alter table turns drop column dispatched_awake;
