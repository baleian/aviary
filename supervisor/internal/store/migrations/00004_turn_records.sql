-- +goose Up
-- A text preview alone cannot tell the viewer that a message has files.
-- +goose StatementBegin
create function aviary_message_files(body json) returns boolean
language sql immutable strict as $$
    select exists (
        select from json_array_elements(body -> 'parts') p
        where p -> 'url' is not null or p -> 'raw' is not null
    )
$$;
-- +goose StatementEnd

-- Keep exact message bytes. The preview carries enough information to
-- find attachments and avoid showing stale surface values.
create table turn_messages (
    turn_id uuid primary key references turns (id),
    submission_key bytea,
    message json not null,

    preview_message_id text generated always as
        (case when octet_length(message::text) > 8192 then message ->> 'messageId' end) stored,
    preview text generated always as
        (case when octet_length(message::text) > 8192 then left(message -> 'parts' -> 0 ->> 'text', 512) end) stored,
    preview_files boolean generated always as
        (case when octet_length(message::text) > 8192 then aviary_message_files(message) end) stored,
    surface_task text generated always as (
        case when octet_length(message::text) > 8192 then
            case when length(message #>> '{referenceTaskIds,0}') = 36
                  and json_typeof(message #> '{metadata,a2uiRendererDataModel,surfaces}') = 'object'
                 then message #>> '{referenceTaskIds,0}' end
        end
    ) stored
);

create unique index turn_messages_submission on turn_messages (submission_key)
    where submission_key is not null;

-- The files that clients upload for messages to name. The object storage
-- keeps their bytes.
create table files (
    id uuid primary key,
    agent_id uuid not null references agents (id),
    -- The turn whose message named the file first.
    turn_id uuid references turns (id),
    uploader_issuer text,
    uploader_subject text,
    name text not null,
    media_type text not null,
    size bigint not null,
    created_at timestamptz not null default now(),
    -- An upload may outlast the retention period for unused files.
    upload_until timestamptz
);

-- For the files that no message names, which are deleted after a while.
create index files_unnamed on files (created_at) where turn_id is null;
create index files_turn on files (turn_id) where turn_id is not null;

-- Updates retain an item's original position. A field has its JSON in base64,
-- since jsonb has no NUL, and names the bodies that have the rest of it.
create table turn_items (
    turn_id uuid not null references turns (id),
    seq integer not null,
    message_id text not null default '',
    item json not null,
    fields jsonb not null default '{}',
    primary key (turn_id, seq)
);

-- Match the stored headers directly. Extracting a JSON key would also
-- decode unrelated tool IDs, which can contain escaped NULs.
create index turn_items_message on turn_items (turn_id, seq)
    where item::text = '{"type":"message"}';
create index turn_items_surface on turn_items (turn_id, seq)
    where item::text like '{"id":%,"type":"surface"}';

-- What is too long for an item. Only one item names a body. A body can grow,
-- so whoever was told of its first bytes finds them as they were.
create table turn_bodies (
    owner uuid not null references turns (id) on delete cascade,
    body text not null check (body <> ''),
    start_byte bigint not null check (start_byte >= 0),
    data bytea not null check (octet_length(data) between 1 and 65536),
    digest bytea not null check (octet_length(digest) = 32),
    primary key (owner, body, start_byte)
);

-- +goose StatementBegin
create function aviary_named(fields jsonb) returns setof text language sql immutable as $$
    select b->>'body' from jsonb_each(fields) f, jsonb_array_elements(f.value->'bodies') b
$$;
-- +goose StatementEnd

-- Both checkpoint paths call this after fencing the writer. A patch keeps
-- omitted fields. The pieces of a body come in order, and before the item
-- that names it, in this save or in earlier ones.
-- +goose StatementBegin
create function aviary_save_items(
    target uuid, positions integer[], headers json[], messages text[], changed jsonb[], patches integer[],
    names text[], offsets bigint[], pieces bytea[], digests bytea[]
) returns boolean language plpgsql as $$
begin
    insert into turn_bodies (owner, body, start_byte, data, digest)
    select target, unnest(names), unnest(offsets), unnest(pieces), unnest(digests);

    insert into turn_items (turn_id, seq, item, message_id, fields)
    select target, unnest(positions), unnest(headers), unnest(messages), unnest(changed)
    on conflict (turn_id, seq) do update set
        item = excluded.item,
        fields = case when excluded.seq = any(patches) then turn_items.fields || excluded.fields else excluded.fields end;

    if exists (
        select from (
            select unnest(names) as body, unnest(offsets) as before, true as next
            union all select b->>'body', (b->>'end')::bigint, false
            from unnest(changed) c, jsonb_each(c) f, jsonb_array_elements(f.value->'bodies') b
        ) needed cross join lateral (
            select coalesce((select t.start_byte + octet_length(t.data) from turn_bodies t
                where t.owner = target and t.body = needed.body and t.start_byte < before
                order by t.start_byte desc limit 1), 0) as stored
        ) of_it where stored < before or next and stored > before
    ) then
        raise data_exception using message = 'a body is not whole';
    end if;
    return true;
end
$$;
-- +goose StatementEnd

-- An item that changes lets go of the bodies that it no longer names.
-- +goose StatementBegin
create function aviary_retire_bodies() returns trigger language plpgsql as $$
begin
    delete from turn_bodies b
    using replaced o join saved n using (turn_id, seq), lateral aviary_named(o.fields) named
    where b.owner = o.turn_id and b.body = named and named not in (select aviary_named(n.fields));
    return null;
end
$$;
-- +goose StatementEnd

create trigger retire_bodies after update on turn_items referencing new table as saved old table as replaced
    for each statement execute function aviary_retire_bodies();

-- No item may have come to name a body: the value was replaced before it was
-- saved, or the sandbox died while it sent the body. At the end of the turn,
-- once its last items are saved, nothing can name it any more.
-- +goose StatementBegin
create function aviary_sweep_turn() returns trigger language plpgsql as $$
begin
    delete from turn_bodies b using (
        select distinct body from turn_bodies where owner = new.id
        except select aviary_named(fields) from turn_items where turn_id = new.id) unnamed
    where b.owner = new.id and b.body = unnamed.body;
    return null;
end
$$;
-- +goose StatementEnd

create constraint trigger sweep_turn after update of ended_at on turns
    deferrable initially deferred
    for each row when (old.ended_at is null and new.ended_at is not null) execute function aviary_sweep_turn();

-- Approval requests and calls waiting on surfaces share the runner's
-- request IDs. An answer is deliverable until the runner resolves it.
create table turn_requests (
    turn_id uuid not null,
    request_id text not null check (request_id <> ''),
    request_seq bigint not null check (request_seq > 0),
    item_seq integer not null check (item_seq > 0),
    surface_id text check (surface_id <> ''),
    -- What an approval asks leave for, in short. Lists of sessions show it,
    -- and the request can be as large as the file that a tool is to write.
    tool_kind text,
    title text,
    description text,
    request json,

    answered_at timestamptz,
    answered_by json,
    answer_message_id text check (answer_message_id <> ''),
    answer_hash bytea check (octet_length(answer_hash) = 32),
    message json,
    option_id text check (option_id <> ''),
    reply json,

    resolved_seq bigint,
    cancelled boolean not null default false,

    primary key (turn_id, request_id),
    foreign key (turn_id, item_seq) references turn_items (turn_id, seq) on delete cascade,
    check (resolved_seq is null or resolved_seq > request_seq),
    check (not cancelled or resolved_seq is not null),
    check (resolved_seq is null or cancelled or answered_at is not null),
    check ((request is not null) = (surface_id is null and resolved_seq is null)),
    check ((answered_at is null) = (answer_message_id is null)),
    check ((answered_at is null) = (answer_hash is null)),
    check ((option_id is not null) = (answered_at is not null and resolved_seq is null and surface_id is null)),
    check ((reply is not null) = (answered_at is not null and resolved_seq is null and surface_id is not null)),
    -- A cancelled surface never gets a public answer item.
    check ((message is not null) = (answered_at is not null and
           (resolved_seq is null or (cancelled and surface_id is not null)))),
    check (answered_by is null or message is not null),
    check (json_typeof(request) = 'object' and json_typeof(reply) = 'object'
           and json_typeof(message) = 'object' and json_typeof(answered_by) = 'object')
);

create index turn_requests_open on turn_requests (turn_id, request_seq) where resolved_seq is null;
create unique index turn_requests_answers on turn_requests (turn_id, answer_message_id)
    where answer_message_id is not null;

-- +goose Down
drop table turn_requests;
drop trigger sweep_turn on turns;
drop function aviary_sweep_turn();
drop function aviary_save_items(uuid, integer[], json[], text[], jsonb[], integer[], text[], bigint[], bytea[], bytea[]);
drop table turn_bodies;
drop table turn_items;
drop function aviary_retire_bodies();
drop function aviary_named(jsonb);
drop table files;
drop table turn_messages;
drop function aviary_message_files(json);
