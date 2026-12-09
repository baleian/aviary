-- +goose Up
set local lock_timeout = '5s';

-- For listing the sessions of agents that have not ended, by ID and by when
-- they were active last, and for counting them: however many have ended.
drop index sessions_open;
create index sessions_open on sessions (agent_id, id) where ended_at is null;
create index sessions_open_active on sessions (agent_id, active_at, id) where ended_at is null;

-- For finding, as a session is deleted, the sessions that its agent opened
-- and those of its chain, and the files that the messages of its turns
-- named.
create index sessions_parent on sessions (parent_id) where parent_id is not null;
create index sessions_root on sessions (root_id) where root_id is not null;
create index files_turn on files (turn_id) where turn_id is not null;

-- Tells that a session is gone with the space of its agent, which nothing
-- tells once its row is.
-- +goose StatementBegin
create function aviary_notify_session_deleted() returns trigger language plpgsql as $$
begin
    perform pg_notify('aviary_changes', json_build_object(
        'kind', 'session', 'id', old.id,
        'space', (select space_id from agents where agents.id = old.agent_id))::text);
    return null;
end
$$;
-- +goose StatementEnd

drop trigger sessions_changed on sessions;
create trigger sessions_changed after insert or update on sessions
    for each row execute function aviary_notify_change('session', 'id');
create trigger sessions_deleted after delete on sessions
    for each row execute function aviary_notify_session_deleted();

-- +goose Down
set local lock_timeout = '5s';

drop trigger sessions_deleted on sessions;
drop trigger sessions_changed on sessions;
create trigger sessions_changed after insert or update or delete on sessions
    for each row execute function aviary_notify_change('session', 'id');
drop function aviary_notify_session_deleted();

drop index files_turn;
drop index sessions_root;
drop index sessions_parent;
drop index sessions_open_active;
drop index sessions_open;
create index sessions_open on sessions (agent_id) where ended_at is null;
