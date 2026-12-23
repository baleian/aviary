-- +goose Up
set local lock_timeout = '5s';

-- The session writer survives prompt boundaries. A fresh Runner has a
-- different stream even when the harness restores the same conversation.
create table session_receivers (
    session_id uuid primary key references sessions on delete cascade,
    sandbox_uid text,
    setup bytea,
    stream_id uuid,
    harness_id uuid,
    required_through bigint not null default 0,
    turn_id uuid not null,
    control_seq bigint not null default 0,
    through bigint not null default 0,
    listening boolean not null default true,
    busy boolean not null default false,
    tail_until timestamptz,
    -- Keep receiving the first model response without extending access.
    model_until timestamptz,
    recover_by timestamptz,
    lost_at timestamptz,
    check (not listening or (stream_id is not null and harness_id is not null))
);
create index receiving_sessions on session_receivers (session_id) where listening;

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

create table session_events (
    session_id uuid not null references sessions on delete cascade,
    stream_id uuid not null,
    seq bigint not null,
    harness_id uuid not null,
    work bigint,
    name text not null,
    body bytea not null,
    received_at timestamptz not null default now(),
    primary key (session_id, stream_id, seq)
);

-- Registration and capability changes may precede the first run.
create table session_children (
    session_id uuid not null references sessions on delete cascade,
    harness_id uuid not null,
    child text not null,
    title text,
    cancellable boolean not null default false
);
create unique index session_child on session_children (session_id, harness_id, md5(child));

create table session_work (
    session_id uuid not null references sessions on delete cascade,
    stream_id uuid not null,
    start_seq bigint not null,
    turn_id uuid,
    charged_to uuid not null,
    parent text,
    child text,
    terminal_session text,
    terminal_id text,
    check (num_nonnulls(parent, child, terminal_id) = 1 and (terminal_session is null) = (terminal_id is null)),
    title text,
    cancellable boolean not null,
    state text not null,
    stop_reason text,
    ended_at timestamptz,
    cancel_issuer text,
    cancel_subject text,
    cancel_at timestamptz,
    confirm_by timestamptz,
    primary key (session_id, stream_id, start_seq)
);
create index open_work on session_work (session_id, turn_id) where ended_at is null;

create index terminal_exits on session_work (session_id, stream_id, ended_at)
    where terminal_id is not null and state = 'idle';

create table session_questions (
    session_id uuid not null references sessions on delete cascade,
    stream_id uuid not null,
    request_seq bigint not null,
    work bigint,
    option_id text,
    answered_at timestamptz,
    confirm_by timestamptz,
    outcome text,
    primary key (session_id, stream_id, request_seq)
);
create index open_questions on session_questions (session_id) where outcome is null;

-- A prompt with independent output holds a second grant until its
-- background work settles. Its own generation and digest stay immutable.
create table session_generation (
    turn_id uuid primary key references turns on delete cascade,
    session_id uuid not null,
    root_id uuid not null,
    events bigint not null,
    bytes bigint not null,
    settled boolean not null default false
);
create index open_generation on session_generation (session_id) where not settled;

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

-- +goose StatementBegin
create function aviary_lose_activity(target uuid) returns void language plpgsql as $$
begin
    update session_work set state = 'unknown', ended_at = now()
    where session_id = target and ended_at is null;
    update session_questions set outcome = 'unknown'
    where session_id = target and outcome is null;
    delete from session_children where session_id = target;
    perform aviary_release_generation(target, true);
end
$$;
-- +goose StatementEnd

-- +goose StatementBegin
create function aviary_close_receiver() returns trigger language plpgsql as $$
begin
    update session_receivers set listening = false, busy = false, tail_until = null, model_until = null, lost_at = now()
    where session_id = new.id and listening;
    if found then
        perform aviary_lose_activity(new.id);
    end if;
    return null;
end
$$;
-- +goose StatementEnd

create trigger end_receiver after update of ended_at on sessions
    for each row when (old.ended_at is null and new.ended_at is not null)
    execute function aviary_close_receiver();

-- NULL denies access. The zero UUID allows session-scoped calls without
-- authorizing a new delegation on behalf of an ambiguous parent.
-- +goose StatementBegin
create function aviary_caller(target uuid) returns uuid language sql stable as $$
    with receiver as (
        select session_id, stream_id, listening, busy, tail_until, model_until, recover_by, lost_at from session_receivers
        where session_id = target and sandbox_uid = (select sandbox_uid from sessions where id = target)
    ), callers as (
        select t.id as turn_id, true as authorized from turns t
        where t.session_id = target and t.state = 'running' and t.ended_at is null
          and t.cancel_requested_at is null and t.failure_reason is null
          and not exists (select from receiver where lost_at is not null)
        union all
        -- A terminal can make the origin ambiguous, but cannot authorize
        -- calls by itself. A parent waiting for input can still answer,
        -- and one waiting for the model can send its request again.
        select case when w.child is not null then w.turn_id end,
            w.terminal_id is null or greatest(r.tail_until, r.model_until) > now() or exists (
                select from session_questions q where q.session_id = r.session_id and q.outcome is null)
        from receiver r
        left join session_work w on w.session_id = r.session_id and w.ended_at is null
        where r.listening and (r.busy or greatest(r.tail_until, r.model_until) > now())
          and (r.recover_by is null or r.recover_by > now())
    )
    select case when bool_or(authorized) is not true then null
                -- The parent can be responding to a terminal exit even
                -- when a single child remains. Child output can extend
                -- tail_until, so check the exit's own timestamp.
                when count(turn_id) = count(*) and count(distinct turn_id) = 1
                  and not exists (
                    select from receiver r where r.model_until > now() or
                      (r.tail_until > now() and exists (
                        select from session_work w
                        where w.session_id = r.session_id and w.stream_id = r.stream_id
                          and w.terminal_id is not null and w.state = 'idle'
                          and w.ended_at > now() - interval '2 seconds')))
                then min(turn_id::text)::uuid
                else '00000000-0000-0000-0000-000000000000'::uuid end
    from callers
$$;
-- +goose StatementEnd

-- +goose Down
set local lock_timeout = '5s';
drop function aviary_caller(uuid);
drop trigger end_receiver on sessions;
drop function aviary_close_receiver();
drop function aviary_lose_activity(uuid);
drop function aviary_release_generation(uuid, boolean);
drop view held_worker_places;
drop table session_generation, session_questions, session_work, session_children, session_events, session_receivers;
