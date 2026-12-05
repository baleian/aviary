-- +goose Up
set local lock_timeout = '5s';

-- A session that an agent opened over A2A names the session from which the
-- agent called and the first session of that chain, and its depth counts
-- the agents above it. A session that a client opened names neither, and its
-- depth is 0.
alter table sessions
    add column parent_id uuid references sessions (id),
    add column root_id uuid references sessions (id),
    add column depth integer not null default 0;

-- +goose Down
set local lock_timeout = '5s';

alter table sessions
    drop column parent_id,
    drop column root_id,
    drop column depth;
