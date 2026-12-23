-- +goose Up
set local lock_timeout = '5s';

-- Clients refer to work and approvals by ID. The store assigns the IDs in
-- time order, so that a list can continue across Runner streams. A default
-- only fills the rows from before: a random ID has no place in that order.
alter table session_work
    add column id uuid not null default gen_random_uuid(),
    add column description text,
    add column started_at timestamptz not null default now(),
    -- Its later output was not kept.
    add column output_truncated boolean not null default false;
alter table session_work alter column id drop default;
create unique index session_work_id on session_work (session_id, id);
create index session_work_ended on session_work (session_id, ended_at, id) where ended_at is not null and parent is null;
-- A response that the agent began by itself follows a turn.
create index session_responses on session_work (session_id, charged_to, id) where parent is not null;

alter table session_children add column description text;

alter table session_questions add column id uuid not null default gen_random_uuid();
alter table session_questions alter column id drop default;
create unique index session_question_id on session_questions (session_id, id);

-- Read the output of one command without the output recorded beside it.
create index work_events on session_events (session_id, stream_id, work, seq) where work is not null;

-- A session also waits for its owner while background work asks.
alter table session_status add column asking boolean not null default false;
update session_status set asking = true where session_id in (
    select session_id from session_questions where outcome is null and option_id is null);
drop index session_status_active, session_status_owner;
alter table session_status drop column status;
alter table session_status add column status text generated always as (
    case when waiting_seq is not null or asking then 'waiting'
         when state = 'dispatching' then 'running'
         when state in ('queued', 'running', 'failed') then state
         else 'idle' end
) stored;
create index session_status_active on session_status (agent_id, status, active_at, session_id);
create index session_status_owner on session_status (agent_id, owner_subject, owner_issuer, status)
    where owner_subject is not null;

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

-- +goose Down
set local lock_timeout = '5s';

drop trigger questions_changed on session_questions;
drop function aviary_question_status();
drop trigger work_changed on session_work;
drop function aviary_notify_work();

drop index session_status_active, session_status_owner;
alter table session_status drop column status, drop column asking;
alter table session_status add column status text generated always as (
    case when waiting_seq is not null then 'waiting'
         when state = 'dispatching' then 'running'
         when state in ('queued', 'running', 'failed') then state
         else 'idle' end
) stored;
create index session_status_active on session_status (agent_id, status, active_at, session_id);
create index session_status_owner on session_status (agent_id, owner_subject, owner_issuer, status)
    where owner_subject is not null;

drop index work_events;
alter table session_questions drop column id;
alter table session_children drop column description;
drop index session_responses, session_work_ended;
alter table session_work drop column id, drop column description, drop column started_at, drop column output_truncated;
