-- +goose Up
-- Keep only open sessions here. A list by status and the counts for a space
-- can then use the same classification without reading the turn history.
-- The newest turn and the one awaiting input can be different. At most one
-- turn per session can be dispatched, and only that turn can await input.
create table session_status (
    session_id uuid primary key references sessions (id) on delete cascade,
    agent_id uuid not null,
    owner_issuer text,
    owner_subject text,
    active_at timestamptz not null,
    -- The newest turn.
    seq integer not null default 0,
    state text,
    waiting_seq integer,
    -- Background work asks.
    asking boolean not null default false,
    -- When the session began to wait. Turns and background work can ask at
    -- the same time, and the wait lasts until none of their requests is open.
    waiting_since timestamptz,
    status text generated always as (
        case when waiting_seq is not null or asking then 'waiting'
             when state = 'dispatching' then 'running'
             when state in ('queued', 'running', 'failed') then state
             else 'idle' end
    ) stored
);

create index session_status_active on session_status (agent_id, status, active_at, session_id);
create index session_status_owner on session_status (agent_id, owner_subject, owner_issuer, status)
    where owner_subject is not null;
create index session_status_waiting on session_status (agent_id, waiting_since, session_id)
    where status = 'waiting';

-- +goose StatementBegin
create function aviary_open_session() returns trigger language plpgsql as $$
begin
    if new.ended_at is not null then
        if tg_op = 'UPDATE' then
            delete from session_status where session_id = new.id;
        end if;
    elsif tg_op = 'INSERT' then
        insert into session_status (session_id, agent_id, owner_issuer, owner_subject, active_at)
        values (new.id, new.agent_id, new.owner_issuer, new.owner_subject, new.active_at);
    else
        update session_status set active_at = new.active_at where session_id = new.id;
    end if;
    return null;
end
$$;
-- +goose StatementEnd

create trigger sessions_status after insert or update of active_at, ended_at on sessions
    for each row execute function aviary_open_session();

-- The queue can change as a running turn starts or stops waiting. Update
-- just the fields the turn owns, using the locked row's sequence numbers.
-- +goose StatementBegin
create function aviary_turn_status() returns trigger language plpgsql as $$
declare
    waiting boolean := new.waiting_since is not null and new.ended_at is null
        and new.cancel_requested_at is null and new.failure_reason is null;
begin
    update session_status
    set seq = greatest(seq, new.seq),
        state = case when seq <= new.seq then new.state else state end,
        waiting_seq = case when waiting then new.seq
                           when waiting_seq = new.seq then null else waiting_seq end
    where session_id = new.session_id and (seq <= new.seq or waiting or waiting_seq = new.seq);
    return null;
end
$$;
-- +goose StatementEnd

create trigger turns_status after insert or update of state, waiting_since, ended_at, cancel_requested_at, failure_reason on turns
    for each row execute function aviary_turn_status();

-- Update the status at commit, after the output of the turns is charged, in
-- the lock order of a turn that opens a wait. Lock the row before looking for
-- open questions, so that a question saved meanwhile is not overlooked.
-- +goose StatementBegin
create function aviary_question_status() returns trigger language plpgsql as $$
begin
    perform from session_status where session_id = new.session_id for update;
    update session_status s set asking = not s.asking
    where s.session_id = new.session_id and s.asking <> exists (
        select from session_questions q
        where q.session_id = new.session_id and q.outcome is null and q.option_id is null);
    perform pg_notify('aviary_changes', json_build_object(
        'kind', 'approval', 'id', new.id, 'session', new.session_id)::text);
    perform pg_notify('aviary_changes', json_build_object('kind', 'session', 'id', new.session_id)::text);
    return null;
end
$$;
-- +goose StatementEnd

create constraint trigger questions_changed after insert or update on session_questions
    deferrable initially deferred for each row execute function aviary_question_status();

-- A trigger that runs before the update cannot read the generated status.
-- +goose StatementBegin
create function aviary_waiting_since() returns trigger language plpgsql as $$
begin
    new.waiting_since := case when new.waiting_seq is not null or new.asking
                              then coalesce(old.waiting_since, statement_timestamp()) end;
    return new;
end
$$;
-- +goose StatementEnd

create trigger session_status_waits before update of waiting_seq, asking on session_status
    for each row execute function aviary_waiting_since();

-- +goose Down
drop trigger questions_changed on session_questions;
drop function aviary_question_status();
drop trigger turns_status on turns;
drop function aviary_turn_status();
drop trigger sessions_status on sessions;
drop function aviary_open_session();
drop table session_status;
drop function aviary_waiting_since();
