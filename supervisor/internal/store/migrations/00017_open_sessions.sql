-- +goose Up
set local lock_timeout = '5s';

-- For counting the sessions of agents that have not ended.
create index sessions_open on sessions (agent_id) where ended_at is null;

-- +goose Down
set local lock_timeout = '5s';

drop index sessions_open;
