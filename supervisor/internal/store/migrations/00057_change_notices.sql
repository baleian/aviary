-- +goose Up
set local lock_timeout = '5s';

-- PostgreSQL delivers the notice at commit. Trigger arguments name the
-- kind of object, its ID column and, when available, its space column.
-- +goose StatementBegin
create function aviary_notify_change() returns trigger language plpgsql as $$
declare
    changed jsonb := to_jsonb(case when tg_op = 'DELETE' then old else new end);
begin
    perform pg_notify('aviary_changes', json_build_object(
        'kind', tg_argv[0], 'id', changed ->> tg_argv[1], 'space', changed ->> tg_argv[2])::text);
    return null;
end
$$;
-- +goose StatementEnd

create trigger agents_changed after insert or update or delete on agents
    for each row execute function aviary_notify_change('agent', 'id', 'space_id');
create trigger providers_changed after insert or update or delete on providers
    for each row execute function aviary_notify_change('provider', 'id', 'space_id');
create trigger mcp_servers_changed after insert or update or delete on mcp_servers
    for each row execute function aviary_notify_change('mcp_server', 'id', 'space_id');
create trigger agent_mcp_servers_changed after insert or update or delete on agent_mcp_servers
    for each row execute function aviary_notify_change('agent', 'agent_id');

-- Include the space in the deletion notice while the agent is still known.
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

create trigger sessions_changed after insert or update on sessions
    for each row execute function aviary_notify_change('session', 'id');
create trigger sessions_deleted after delete on sessions
    for each row execute function aviary_notify_session_deleted();

create trigger spaces_changed after insert or update or delete on spaces
    for each row execute function aviary_notify_change('space', 'id', 'id');
-- A checkpoint alone does not change the session shown to a caller.
create trigger turns_changed after insert or delete or update of
    state, started_at, cancel_requested_at, ended_at, waiting_since, failure_reason,
    record_incomplete, forgotten_at, forgotten_after on turns
    for each row execute function aviary_notify_change('session', 'session_id');
create trigger session_mcp_servers_changed after insert or update or delete on session_mcp_servers
    for each row execute function aviary_notify_change('session', 'session_id');

-- The first question starts a wait and turns_changed announces it. Further
-- requests and answers can change what a client should show without moving
-- the wait clock. PostgreSQL folds identical notices in the same transaction.
-- +goose StatementBegin
create function aviary_notify_request() returns trigger language plpgsql as $$
begin
    perform pg_notify('aviary_changes', json_build_object(
        'kind', 'session', 'id', session_id, 'space', null)::text)
    from turns where id = new.turn_id and waiting_since is not null;
    return null;
end
$$;
-- +goose StatementEnd

create trigger requests_changed after insert or update of answered_at, resolved_seq on turn_requests
    for each row execute function aviary_notify_request();

-- +goose Down
set local lock_timeout = '5s';

drop trigger requests_changed on turn_requests;
drop function aviary_notify_request();
drop trigger session_mcp_servers_changed on session_mcp_servers;
drop trigger turns_changed on turns;
drop trigger spaces_changed on spaces;
drop trigger sessions_deleted on sessions;
drop function aviary_notify_session_deleted();
drop trigger sessions_changed on sessions;
drop trigger agent_mcp_servers_changed on agent_mcp_servers;
drop trigger mcp_servers_changed on mcp_servers;
drop trigger providers_changed on providers;
drop trigger agents_changed on agents;
drop function aviary_notify_change();
