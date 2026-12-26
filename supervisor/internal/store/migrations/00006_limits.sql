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
    select p.session_id, p.issuer, p.subject,
           case when p.workspace_uid is null then 'turn' else 'workspace' end as held_by
    from worker_places p
    where p.expires_at > now() and (p.workspace_uid is null or exists (
        select from sessions s where s.id = p.session_id and s.sandbox_uid = p.workspace_uid
          and s.sandbox_state <> 'lost' and s.ended_at is null))
    union all
    -- A prompt can time out before its first child event arrives.
    select r.session_id, s.owner_issuer, s.owner_subject, 'background'
    from session_receivers r join sessions s on s.id = r.session_id
    where r.listening and (r.busy or greatest(r.tail_until, r.model_until) > now() or r.through < r.required_through)
      and s.sandbox_state is distinct from 'asleep';

-- All that keeps sandboxes on the workers, and whose places it takes.
-- Dispatched work owns its place across follower changes. An answer alone
-- cannot take a sleeping sandbox's place back.
create view used_worker_places as
    select session_id, issuer, subject, held_by, null::uuid as turn_id from held_worker_places
    union all
    select t.session_id, t.sender_issuer, t.sender_subject, 'turn', t.id
    from turns t join sessions s on s.id = t.session_id
    where t.ended_at is null and t.state <> 'queued'
      and (t.state = 'dispatching' or s.sandbox_state is distinct from 'asleep' or t.failure_reason is not null);

-- What a prompt's independent output adds until its background work
-- settles. The prompt's own generation and digest stay immutable.
create table session_generation (
    turn_id uuid primary key references turns (id) on delete cascade,
    session_id uuid not null,
    events bigint not null,
    bytes bigint not null,
    settled boolean not null default false
);

create index session_generation_open on session_generation (session_id) where not settled;

-- +goose StatementBegin
create function aviary_settle_generation(target uuid, lost boolean) returns void language sql as $$
    update session_generation g set settled = true
    where g.session_id = target and not g.settled and (lost or (
        not exists (select from session_receivers r where r.session_id = target
                    and r.turn_id = g.turn_id and r.listening)
        and not exists (select from session_work w where w.session_id = target
                        and w.ended_at is null and w.charged_to = g.turn_id)))
$$;
-- +goose StatementEnd

-- +goose Down
drop function aviary_settle_generation(uuid, boolean);
drop table session_generation;
drop view used_worker_places;
drop view held_worker_places;
drop table worker_places;
