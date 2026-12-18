-- +goose Up
set local lock_timeout = '5s';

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
    seq integer not null default 0,
    state text,
    waiting_seq integer,
    status text generated always as (
        case when waiting_seq is not null then 'waiting'
             when state = 'dispatching' then 'running'
             when state in ('queued', 'running', 'failed') then state
             else 'idle' end
    ) stored
);

-- The triggers also cover writes by earlier Supervisors during a rollout.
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

insert into session_status (session_id, agent_id, owner_issuer, owner_subject, active_at, seq, state, waiting_seq)
select s.id, s.agent_id, s.owner_issuer, s.owner_subject, s.active_at, coalesce(last_turn.seq, 0), last_turn.state, waiting.seq
from sessions s
left join lateral (select seq, state from turns where session_id = s.id order by seq desc limit 1) last_turn on true
left join turns waiting on waiting.session_id = s.id and waiting.ended_at is null and waiting.waiting_since is not null
    and waiting.cancel_requested_at is null and waiting.failure_reason is null
where s.ended_at is null;

create index session_status_active on session_status (agent_id, status, active_at, session_id);
create index session_status_owner on session_status (agent_id, owner_subject, owner_issuer, status)
    where owner_subject is not null;

-- +goose Down
set local lock_timeout = '5s';

drop trigger turns_status on turns;
drop function aviary_turn_status();
drop trigger sessions_status on sessions;
drop function aviary_open_session();
drop table session_status;
