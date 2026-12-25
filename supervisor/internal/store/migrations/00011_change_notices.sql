-- +goose Up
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

create trigger spaces_changed after insert or update or delete on spaces
    for each row execute function aviary_notify_change('space', 'id', 'id');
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
create trigger session_mcp_servers_changed after insert or update or delete on session_mcp_servers
    for each row execute function aviary_notify_change('session', 'session_id');

-- A checkpoint alone does not change the session shown to a caller.
create trigger turns_changed after insert or delete or update of
    state, started_at, cancel_requested_at, ended_at, waiting_since, failure_reason,
    record_incomplete, forgotten_at, forgotten_after on turns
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

-- Name the one piece of work that changed. Output changes no row here.
-- +goose StatementBegin
create function aviary_notify_work() returns trigger language plpgsql as $$
begin
    if tg_op = 'UPDATE' and new is not distinct from old then
        return null;
    end if;
    perform pg_notify('aviary_changes', json_build_object(
        'kind', 'work', 'id', new.id, 'session', new.session_id)::text);
    -- The session tells how much of it runs.
    if tg_op = 'INSERT' or new.ended_at is distinct from old.ended_at then
        perform pg_notify('aviary_changes', json_build_object('kind', 'session', 'id', new.session_id)::text);
    end if;
    return null;
end
$$;
-- +goose StatementEnd

create trigger work_changed after insert or update on session_work
    for each row execute function aviary_notify_work();

-- +goose Down
-- Going back further removes the sessions, one file after another. Refuse
-- before the first while there are any, or something of them to delete.
-- +goose StatementBegin
do $$
begin
    if exists (select from sessions) or exists (select from session_cleanup) then
        raise exception 'delete the sessions and wait for their cleanup before removing the schema';
    end if;
end $$;
-- +goose StatementEnd

drop trigger work_changed on session_work;
drop function aviary_notify_work();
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
