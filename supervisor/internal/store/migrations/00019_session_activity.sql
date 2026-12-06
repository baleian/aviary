-- +goose Up
set local lock_timeout = '5s';

-- When the newest message to the session came, by which clients list the
-- sessions that were active last.
alter table sessions add column active_at timestamptz not null default now();
update sessions set active_at = coalesce(
    (select max(turns.created_at) from turns where turns.session_id = sessions.id), sessions.created_at);

-- For listing the sessions of an agent, and an owner's of an agent, by when
-- they were active last.
create index sessions_active on sessions (agent_id, active_at, id);
create index sessions_owner_active on sessions (agent_id, owner_subject, owner_issuer, active_at, id)
    where owner_subject is not null;

-- +goose Down
set local lock_timeout = '5s';

drop index sessions_owner_active;
drop index sessions_active;
alter table sessions drop column active_at;
