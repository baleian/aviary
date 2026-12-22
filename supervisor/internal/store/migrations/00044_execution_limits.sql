-- +goose Up
set local lock_timeout = '5s';

-- Temporary uses only. A fork does not have a session row yet. Each
-- workspace has its own lease, even if it shares a sandbox with a turn.
create table worker_places (
    token uuid primary key,
    session_id uuid not null,
    turn_id uuid unique references turns (id) on delete cascade,
    workspace_uid text,
    issuer text not null,
    subject text not null,
    expires_at timestamptz not null,
    check (turn_id is null or workspace_uid is null)
);
create index worker_places_expiry on worker_places (expires_at);
create index worker_places_workspace on worker_places (session_id, workspace_uid, expires_at) where workspace_uid is not null;
create index worker_places_sender on worker_places (issuer, subject);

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

-- +goose Down
set local lock_timeout = '5s';

drop trigger turns_usage_generation on turns;
drop function aviary_settle_generation();
drop table delegation_budgets;
drop table worker_places;
