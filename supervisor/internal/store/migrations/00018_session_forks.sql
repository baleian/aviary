-- +goose Up
set local lock_timeout = '5s';

-- The session that a session was forked from: it went on from that
-- session's last turn, with copies of its turns and of its sandbox.
alter table sessions add column forked_from uuid references sessions (id) on delete set null;

-- For forgetting the session that the forks of a deleted session came from.
create index sessions_forked_from on sessions (forked_from) where forked_from is not null;

-- +goose Down
set local lock_timeout = '5s';

drop index sessions_forked_from;
alter table sessions drop column forked_from;
