-- +goose Up
-- For listing the sessions of agents that have not ended, by ID and by when
-- they were active last, and for counting them: however many have ended.
create index sessions_open on sessions (agent_id, id) where ended_at is null;
create index sessions_open_active on sessions (agent_id, active_at, id) where ended_at is null;

-- For finding, as a session is deleted, the sessions that its agent opened
-- and those of its chain, and the files that the messages of its turns
-- named.
create index sessions_parent on sessions (parent_id) where parent_id is not null;
create index sessions_root on sessions (root_id) where root_id is not null;
create index files_turn on files (turn_id) where turn_id is not null;

-- +goose Down
drop index files_turn;
drop index sessions_root;
drop index sessions_parent;
drop index sessions_open_active;
drop index sessions_open;
