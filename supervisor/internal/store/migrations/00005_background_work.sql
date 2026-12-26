-- +goose Up
-- The session writer survives prompt boundaries. A fresh Runner has a
-- different stream even when the harness restores the same conversation.
create table session_receivers (
    session_id uuid primary key references sessions (id) on delete cascade,
    turn_id uuid not null,
    stream_id uuid,
    harness_id uuid,
    sandbox_uid text,
    setup bytea,
    control_seq bigint not null default 0,
    through bigint not null default 0,
    required_through bigint not null default 0,
    listening boolean not null default true,
    busy boolean not null default false,
    tail_until timestamptz,
    -- Keep receiving the first model response without extending access.
    model_until timestamptz,
    recover_by timestamptz,
    lost_at timestamptz,
    check (not listening or (stream_id is not null and harness_id is not null))
);

create index session_receivers_listening on session_receivers (session_id) where listening;

create table session_events (
    session_id uuid not null references sessions (id) on delete cascade,
    stream_id uuid not null,
    seq bigint not null,
    harness_id uuid not null,
    work bigint,
    name text not null,
    received_at timestamptz not null default now(),
    body bytea not null,
    -- Where the rest of its long values is, if it has any.
    bodies jsonb,
    primary key (session_id, stream_id, seq)
);

-- As turn_bodies, but any number of events of the stream can name a body, and
-- none lets go of it.
create table session_bodies (
    session_id uuid not null references sessions (id) on delete cascade,
    owner uuid not null,
    body text not null check (body <> ''),
    start_byte bigint not null check (start_byte >= 0),
    data bytea not null check (octet_length(data) between 1 and 65536),
    digest bytea not null check (octet_length(digest) = 32),
    primary key (session_id, owner, body, start_byte)
);

-- Read the output of one command without the output recorded beside it.
create index session_events_work on session_events (session_id, stream_id, work, seq) where work is not null;

-- Registration and capability changes may precede the first run.
create table session_children (
    session_id uuid not null references sessions (id) on delete cascade,
    harness_id uuid not null,
    child text not null,
    title text,
    description text,
    cancellable boolean not null default false
);

create unique index session_children_child on session_children (session_id, harness_id, md5(child));

-- A command, a subagent, or a response that the parent began by itself.
create table session_work (
    session_id uuid not null references sessions (id) on delete cascade,
    stream_id uuid not null,
    start_seq bigint not null,
    -- Clients refer to work by its ID. The store assigns IDs in time order,
    -- so that a list can continue across Runner streams.
    id uuid not null,
    turn_id uuid,
    charged_to uuid not null,
    parent text,
    child text,
    terminal_session text,
    terminal_id text,
    title text,
    description text,
    cancellable boolean not null,

    state text not null,
    stop_reason text,
    -- Its later output was not kept.
    output_truncated boolean not null default false,
    started_at timestamptz not null default now(),
    ended_at timestamptz,
    cancel_issuer text,
    cancel_subject text,
    cancel_at timestamptz,
    confirm_by timestamptz,

    -- What a response took, as a turn keeps it.
    total_tokens bigint,
    input_tokens bigint,
    output_tokens bigint,
    thought_tokens bigint,
    cached_read_tokens bigint,
    cached_write_tokens bigint,

    primary key (session_id, stream_id, start_seq),
    check (num_nonnulls(parent, child, terminal_id) = 1 and (terminal_session is null) = (terminal_id is null))
);

create unique index session_work_id on session_work (session_id, id);
create index session_work_open on session_work (session_id, turn_id) where ended_at is null;
create index session_work_ended on session_work (session_id, ended_at, id) where ended_at is not null and parent is null;
create index session_work_exits on session_work (session_id, stream_id, ended_at)
    where terminal_id is not null and state = 'idle';
-- A response that the agent began by itself follows a turn.
create index session_work_responses on session_work (session_id, charged_to, id) where parent is not null;
create index session_work_usage on session_work (started_at) where total_tokens is not null;

create table session_questions (
    session_id uuid not null references sessions (id) on delete cascade,
    stream_id uuid not null,
    request_seq bigint not null,
    -- In time order, as that of work.
    id uuid not null,
    work bigint,
    -- What it asks leave for, in short, as turn_requests has it.
    tool_kind text,
    title text,
    description text,
    option_id text,
    answered_at timestamptz,
    confirm_by timestamptz,
    outcome text,
    primary key (session_id, stream_id, request_seq)
);

create unique index session_questions_id on session_questions (session_id, id);
create index session_questions_open on session_questions (session_id) where outcome is null;

-- +goose StatementBegin
-- The reason tells why nobody can say how the work went, if anything does.
create function aviary_lose_activity(target uuid, reason text) returns void language plpgsql as $$
begin
    update session_work set state = 'unknown', stop_reason = reason, ended_at = now()
    where session_id = target and ended_at is null;
    update session_questions set outcome = 'unknown'
    where session_id = target and outcome is null;
    delete from session_children where session_id = target;
    -- The sandbox may have died while it sent a body. A stream that goes on
    -- can still name what it sent.
    delete from session_bodies b using (
        select distinct owner, body from session_bodies s where session_id = target and not exists (
            select from session_receivers r where r.session_id = target and r.listening and r.stream_id = s.owner)
        except select e.stream_id, n->>'body' from session_events e, jsonb_array_elements(e.bodies) n
        where e.session_id = target and e.bodies is not null) unnamed
    where b.session_id = target and b.owner = unnamed.owner and b.body = unnamed.body;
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
        perform aviary_lose_activity(new.id, null);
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
drop function aviary_caller(uuid);
drop trigger end_receiver on sessions;
drop function aviary_close_receiver();
drop function aviary_lose_activity(uuid, text);
drop table session_questions;
drop table session_work;
drop table session_children;
drop table session_bodies;
drop table session_events;
drop table session_receivers;
