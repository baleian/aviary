-- +goose Up
set local lock_timeout = '5s';

-- The empty pair is the shared account of an installation without sign-in.
-- Debt decays with database time. Reclaiming space never refunds writes.
create table storage_accounts (
    issuer text not null,
    subject text not null,
    records bigint not null default 0 check (records >= 0),
    files bigint not null default 0 check (files >= 0),
    actions double precision not null default 0,
    actions_at timestamptz not null default now(),
    written double precision not null default 0,
    written_at timestamptz not null default now(),
    write_rate bigint not null default 0,
    primary key (issuer, subject)
);

-- A copy belongs to the caller of fork, independent of the original
-- authors. Delivery receipts (turn_requests) are not copied.
create table turn_storage (
    turn_id uuid primary key references turns (id) on delete cascade,
    issuer text not null,
    subject text not null,
    bytes bigint not null check (bytes >= 0),
    receipts bigint not null default 0 check (receipts >= 0),
    written bigint not null default 0 check (written >= 0)
);

-- Reserve before copying. An unfinished copy becomes cleanup work on
-- expiry. File charges outlive the session until object deletion succeeds.
create table fork_storage (
    id uuid primary key,
    issuer text not null,
    subject text not null,
    bytes bigint not null,
    expires_at timestamptz not null
);
create index fork_storage_expiry on fork_storage (expires_at);

create table file_storage (
    file_id uuid primary key,
    space_id uuid not null,
    fork_id uuid references fork_storage(id) on delete set null,
    issuer text not null,
    subject text not null,
    bytes bigint not null,
    metadata bigint not null
);
create index file_storage_fork on file_storage (fork_id) where fork_id is not null;

-- A missing row cannot be locked. Serialize only first use with a
-- two-key advisory lock, in a separate namespace from the queue.
-- +goose StatementBegin
create function aviary_lock_account(who text, principal text, wait_for_lock boolean)
returns storage_accounts language plpgsql as $$
declare
    a storage_accounts;
begin
    if wait_for_lock then
        select * into a from storage_accounts where issuer = who and subject = principal for update;
    else
        select * into a from storage_accounts where issuer = who and subject = principal for update nowait;
    end if;
    if found then
        return a;
    end if;
    if wait_for_lock then
        perform pg_advisory_xact_lock(hashtext(who), hashtext(principal));
    elsif not pg_try_advisory_xact_lock(hashtext(who), hashtext(principal)) then
        raise lock_not_available;
    end if;
    insert into storage_accounts(issuer, subject) values (who, principal)
        on conflict do nothing returning * into a;
    if not found then
        -- Another creator committed between the lookup and the lock.
        if not wait_for_lock then
            raise lock_not_available;
        end if;
        select * into strict a from storage_accounts where issuer = who and subject = principal for update;
    end if;
    return a;
end
$$;
-- +goose StatementEnd

-- Wait for only one lock at a time. Roll back the first lock if the
-- second is busy. A queued submission must neither block a checkpoint
-- while waiting for the queue nor stall the queue behind a checkpoint.
-- +goose StatementBegin
create function aviary_lock_queue(who text, principal text) returns storage_accounts language plpgsql as $$
declare
    queue_key bigint := hashtextextended('aviary:queue:' || current_schema(), 0);
    a storage_accounts;
begin
    loop
        begin
            perform pg_advisory_xact_lock(queue_key);
            return aviary_lock_account(who, principal, false);
        exception when lock_not_available then
            null;
        end;
        begin
            a := aviary_lock_account(who, principal, true);
            if pg_try_advisory_xact_lock(queue_key) then
                return a;
            end if;
            raise lock_not_available;
        exception when lock_not_available then
            null;
        end;
    end loop;
end
$$;
-- +goose StatementEnd

-- +goose StatementBegin
create function aviary_allocate(who text, principal text, db_bytes bigint, object_bytes bigint,
                                max_records bigint, max_files bigint, action_rate bigint, byte_rate bigint,
                                preview boolean, lock_queue boolean default false) returns text language plpgsql as $$
declare
    a storage_accounts;
    at_time timestamptz;
    cost double precision := db_bytes::double precision + object_bytes;
begin
    if preview then
        select * into a from storage_accounts where issuer = who and subject = principal;
    elsif lock_queue then
        a := aviary_lock_queue(who, principal);
    else
        a := aviary_lock_account(who, principal, true);
    end if;
    at_time := clock_timestamp();
    if (max_records > 0 and db_bytes > max_records - coalesce(a.records, 0))
        or (max_files > 0 and object_bytes > 0 and object_bytes > max_files - coalesce(a.files, 0)) then
        return 'storage_full';
    end if;
    a.actions := greatest(0, a.actions - action_rate * greatest(0, extract(epoch from at_time - a.actions_at)) / 60);
    a.written := greatest(0, a.written - a.write_rate * greatest(0, extract(epoch from at_time - a.written_at)) / 60);
    -- One large copy may spend more than a minute's allowance from
    -- idle. Its full debt must drain before another can do so.
    if (action_rate > 0 and a.actions + 1 > action_rate)
        or (byte_rate > 0 and a.written > 0 and a.written + cost > byte_rate) then
        return 'storage_rate';
    end if;
    if not preview then
        update storage_accounts set records = records + db_bytes, files = files + object_bytes,
            actions = case when action_rate > 0 then a.actions + 1 else 0 end,
            written = case when byte_rate > 0 then a.written + cost else 0 end,
            actions_at = greatest(at_time, actions_at), written_at = greatest(at_time, written_at),
            write_rate = byte_rate
        where issuer = who and subject = principal;
    end if;
    return '';
end
$$;
-- +goose StatementEnd

-- Checkpoints, answers and terminal writes settle unconditionally in
-- their original transaction. A replay rejected by the writer fence has
-- no changed rows. Replacement charges the new value but keeps only it.
-- +goose StatementBegin
create function aviary_output(target uuid, added bigint, removed bigint, receipt boolean)
returns void language plpgsql as $$
declare
    delta bigint := added - removed;
begin
    -- Copied items already belong to the reservation. Their turn
    -- charges are installed after copying, before publishing the fork.
    update turn_storage set bytes = bytes + case when receipt then 0 else delta end,
        receipts = receipts + case when receipt then delta else 0 end,
        written = written + added
    where turn_id = target;
end
$$;
-- +goose StatementEnd

-- A request may still open or close a wait after writing its items and
-- receipt. Settle the account at commit, after session_status, in the
-- same lock order as a new message. Each event carries its own delta.
-- +goose StatementBegin
create function aviary_settle_output() returns trigger language plpgsql as $$
declare
    delta bigint := (new.bytes - old.bytes) + (new.receipts - old.receipts);
    added bigint := new.written - old.written;
    at_time timestamptz := clock_timestamp();
begin
    update storage_accounts set records = records + delta,
        written = case when write_rate > 0 then added +
            greatest(0, written - write_rate * greatest(0, extract(epoch from at_time - written_at)) / 60)
            else 0 end,
        written_at = greatest(at_time, written_at)
    where issuer = new.issuer and subject = new.subject;
    return null;
end
$$;
-- +goose StatementEnd

create constraint trigger settle_output after update on turn_storage
    deferrable initially deferred for each row execute function aviary_settle_output();

-- Settle one batch, not one account update per tool call.
-- +goose StatementBegin
create function aviary_items_size() returns trigger language plpgsql as $$
begin
    if tg_op = 'UPDATE' then
        -- A retained generation is append-only. Only its suffix is new.
        perform aviary_output(n.turn_id,
            sum(case when n.item::text = o.item::text then 0 else octet_length(n.item::text) end
                + coalesce((select sum((f.value->>'end')::bigint -
                    case when o.sources->f.key->'generation' = f.value->'generation'
                         then (o.sources->f.key->>'end')::bigint else 0 end)
                    from jsonb_each(n.sources) f), 0))::bigint,
            sum(case when n.item::text = o.item::text then 0 else octet_length(o.item::text) end
                + coalesce((select sum((f.value->>'end')::bigint) from jsonb_each(o.sources) f
                    where f.value->'generation' is distinct from n.sources->f.key->'generation'), 0))::bigint, false)
        from saved n join replaced o using (turn_id, seq) group by n.turn_id;
    else
        -- A message keeps its original ID through every append.
        perform aviary_output(turn_id, sum(octet_length(item::text) + octet_length(message_id)
            + coalesce((select sum((f.value->>'end')::bigint) from jsonb_each(sources) f), 0))::bigint, 0, false)
        from saved group by turn_id;
    end if;
    return null;
end
$$;
-- +goose StatementEnd

create trigger stored_items after insert on turn_items referencing new table as saved
    for each statement execute function aviary_items_size();
create trigger replaced_items after update on turn_items referencing new table as saved old table as replaced
    for each statement execute function aviary_items_size();

-- +goose StatementBegin
create function aviary_receipt_size(r turn_requests) returns bigint language sql immutable as $$
    select coalesce(octet_length(r.request_id),0)::bigint + coalesce(octet_length(r.surface_id),0)
        + coalesce(octet_length(r.request::text),0) + coalesce(octet_length(r.answer_message_id),0)
        + coalesce(octet_length(r.message::text),0) + coalesce(octet_length(r.answered_by::text),0)
        + coalesce(octet_length(r.option_id),0) + coalesce(octet_length(r.reply::text),0)
$$;
-- +goose StatementEnd

-- +goose StatementBegin
create function aviary_detail_size() returns trigger language plpgsql as $$
begin
    if tg_table_name = 'turn_requests' then
        perform aviary_output(new.turn_id, aviary_receipt_size(new), aviary_receipt_size(old), true);
    else
        perform aviary_output(new.id,
            coalesce(octet_length(new.failure_message),0)::bigint + coalesce(octet_length(new.failure_data::text),0),
            coalesce(octet_length(old.failure_message),0)::bigint + coalesce(octet_length(old.failure_data::text),0), false);
    end if;
    return null;
end
$$;
-- +goose StatementEnd

create trigger stored_receipts after insert or update on turn_requests
    for each row execute function aviary_detail_size();
create trigger stored_failure after update of failure_message, failure_data on turns
    for each row when (old.failure_message is distinct from new.failure_message
        or old.failure_data::text is distinct from new.failure_data::text) execute function aviary_detail_size();

-- Acquire several accounts in the same order, including when two
-- Supervisors delete sessions with contributions from the same senders.
-- +goose StatementBegin
create function aviary_release_storage() returns trigger language plpgsql as $$
declare
    owner record;
begin
    if tg_table_name = 'turn_storage' then
        for owner in select issuer, subject, sum(bytes + receipts) as cost
            from removed group by issuer, subject order by issuer, subject
        loop
            update storage_accounts set records = records - owner.cost
            where issuer = owner.issuer and subject = owner.subject;
        end loop;
    else
        for owner in select issuer, subject, sum(bytes) as cost, sum(metadata) as headers
            from removed group by issuer, subject order by issuer, subject
        loop
            update storage_accounts set files = files - owner.cost, records = records - owner.headers
            where issuer = owner.issuer and subject = owner.subject;
        end loop;
    end if;
    return null;
end
$$;
-- +goose StatementEnd
create trigger released_turns after delete on turn_storage referencing old table as removed
    for each statement execute function aviary_release_storage();
create trigger released_files after delete on file_storage referencing old table as removed
    for each statement execute function aviary_release_storage();

-- +goose Down
set local lock_timeout = '5s';

-- Each Down commits separately. Check for saved fields and outstanding
-- cleanup before removing any part of the baseline.
lock table turn_items, session_cleanup in access exclusive mode;
-- +goose StatementBegin
do $$
begin
    if exists (select from turn_items where sources <> '{}') then
        raise exception 'cannot remove saved fields';
    end if;
    if exists (select from session_cleanup) then
        raise exception 'finish pending session cleanup before downgrading';
    end if;
end $$;
-- +goose StatementEnd

drop trigger settle_output on turn_storage;
drop function aviary_settle_output();
drop trigger stored_failure on turns;
drop trigger stored_receipts on turn_requests;
drop trigger replaced_items on turn_items;
drop trigger stored_items on turn_items;
drop function aviary_detail_size();
drop function aviary_receipt_size(turn_requests);
drop function aviary_items_size();
drop function aviary_output(uuid, bigint, bigint, boolean);
drop function aviary_allocate(text, text, bigint, bigint, bigint, bigint, bigint, bigint, boolean, boolean);
drop function aviary_lock_queue(text, text);
drop function aviary_lock_account(text, text, boolean);
drop table file_storage, fork_storage, turn_storage, storage_accounts;
drop function aviary_release_storage();
