-- +goose Up
-- Each workspace has a separate lease, even when sharing a sandbox with a turn.
create table worker_places (
    token uuid primary key,
    session_id uuid not null references sessions (id) on delete cascade,
    turn_id uuid unique references turns (id) on delete cascade,
    workspace_uid text,
    issuer text not null,
    subject text not null,
    expires_at timestamptz not null,
    check (turn_id is null or workspace_uid is null)
);

create index worker_places_expiry on worker_places (expires_at);
create index worker_places_session on worker_places (session_id, workspace_uid, expires_at);
create index worker_places_sender on worker_places (issuer, subject);

-- Places a session can hold between prompts. Multiple handles may share one.
create view held_worker_places as
    select p.session_id, p.issuer, p.subject from worker_places p
    where p.expires_at > now() and (p.workspace_uid is null or exists (
        select from sessions s where s.id = p.session_id and s.sandbox_uid = p.workspace_uid
          and s.sandbox_state <> 'lost' and s.ended_at is null))
    union all
    -- A prompt can time out before its first child event arrives.
    select r.session_id, s.owner_issuer, s.owner_subject
    from session_receivers r join sessions s on s.id = r.session_id
    where r.listening and (r.busy or greatest(r.tail_until, r.model_until) > now() or r.through < r.required_through)
      and s.sandbox_state is distinct from 'asleep';

-- Created on the first delegation. Each open turn holds one full grant.
-- The root and completed descendants may disappear before the last child.
create table delegation_budgets (
    root_id uuid primary key,
    calls integer not null default 1,
    outstanding integer not null default 2,
    unconfirmed integer not null default 0,
    events bigint not null default 0,
    bytes bigint not null default 0
);

-- +goose StatementBegin
create function aviary_settle_generation() returns trigger language plpgsql as $$
declare
    root uuid := coalesce(new.root_turn_id, new.id);
    uncertain boolean := new.execution_id is not null and (new.outcome_unknown or new.record_incomplete);
    remaining integer;
begin
    update delegation_budgets
    set outstanding = outstanding - 1,
        unconfirmed = unconfirmed + uncertain::integer,
        events = events + case when uncertain then 0 else new.recorded_seq end,
        bytes = bytes + case when uncertain then 0 else new.generated_bytes end
    where root_id = root
    returning outstanding into remaining;
    if remaining = 0 then
        delete from delegation_budgets where root_id = root;
    end if;
    return null;
end
$$;
-- +goose StatementEnd

create trigger turns_usage_generation after update of ended_at on turns
    for each row when (old.ended_at is null and new.ended_at is not null)
    execute function aviary_settle_generation();

-- A prompt with independent output holds a second grant until its
-- background work settles. Its own generation and digest stay immutable.
create table session_generation (
    turn_id uuid primary key references turns (id) on delete cascade,
    session_id uuid not null,
    root_id uuid not null,
    events bigint not null,
    bytes bigint not null,
    settled boolean not null default false
);

create index session_generation_open on session_generation (session_id) where not settled;

-- +goose StatementBegin
create function aviary_release_generation(target uuid, lost boolean) returns void language plpgsql as $$
declare
    grant_row session_generation;
begin
    for grant_row in
        update session_generation g set settled = true
        where g.session_id = target and not g.settled and (lost or (
            not exists (select from session_receivers r where r.session_id = target
                        and r.turn_id = g.turn_id and r.listening)
            and not exists (select from session_work w where w.session_id = target
                            and w.ended_at is null and w.charged_to = g.turn_id)))
        returning *
    loop
        update delegation_budgets
        set outstanding = outstanding - 1, unconfirmed = unconfirmed + lost::int,
            events = events + case when lost then 0 else grant_row.events end,
            bytes = bytes + case when lost then 0 else grant_row.bytes end
        where root_id = grant_row.root_id;
        delete from delegation_budgets where root_id = grant_row.root_id and outstanding = 0;
    end loop;
end
$$;
-- +goose StatementEnd

-- +goose Down
drop function aviary_release_generation(uuid, boolean);
drop table session_generation;
drop trigger turns_usage_generation on turns;
drop function aviary_settle_generation();
drop table delegation_budgets;
drop view held_worker_places;
drop table worker_places;
