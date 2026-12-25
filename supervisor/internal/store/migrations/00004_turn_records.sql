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

-- Updates retain an item's original position. The manifest pins each
-- field to its generation, length, format and digest.
create table turn_items (
    turn_id uuid not null references turns (id),
    seq integer not null,
    message_id text not null default '',
    item json not null,
    sources jsonb not null default '{}',
    primary key (turn_id, seq)
);

-- Match the stored headers directly. Extracting a JSON key would also
-- decode unrelated tool IDs, which can contain escaped NULs.
create index turn_items_message on turn_items (turn_id, seq)
    where item::text = '{"type":"message"}';
create index turn_items_surface on turn_items (turn_id, seq)
    where item::text like '{"id":%,"type":"surface"}';

create table turn_segments (
    turn_id uuid not null,
    seq integer not null,
    field text not null check (field <> ''),
    generation bigint not null check (generation > 0),
    start_byte bigint not null check (start_byte >= 0),
    body bytea not null check (octet_length(body) between 1 and 65536),
    digest bytea not null check (octet_length(digest) = 32),
    primary key (turn_id, seq, field, generation, start_byte),
    foreign key (turn_id, seq) references turn_items (turn_id, seq) on delete cascade
);

-- Both checkpoint paths call this after fencing the writer. A patch keeps
-- omitted fields. A replacement retires the old generation in the same
-- snapshot that publishes the new one.
-- +goose StatementBegin
create function aviary_save_items(
    target uuid, positions integer[], headers json[], messages text[], manifests jsonb[], patches integer[],
    owners integer[], names text[], generations bigint[], offsets bigint[], bodies bytea[], digests bytea[]
) returns boolean language sql as $$
    insert into turn_items (turn_id, seq, item, message_id, sources)
    select target, unnest(positions), unnest(headers), unnest(messages), unnest(manifests)
    on conflict (turn_id, seq) do update set
        item = excluded.item,
        sources = case when excluded.seq = any(patches) then
            (case when excluded.sources ? 'content' then turn_items.sources - 'content.data'
                  else turn_items.sources end) || excluded.sources
            else excluded.sources end;

    insert into turn_segments (turn_id, seq, field, generation, start_byte, body, digest)
    select target, unnest(owners), unnest(names), unnest(generations), unnest(offsets), unnest(bodies), unnest(digests);
    select true;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
create function aviary_retire_fields() returns trigger language plpgsql as $$
begin
    delete from turn_segments s
    using replaced o join saved n using (turn_id, seq), lateral jsonb_each(o.sources) f
    where s.turn_id = o.turn_id and s.seq = o.seq and s.field = f.key
      and s.generation = (f.value->>'generation')::bigint
      and f.value->'generation' is distinct from n.sources->f.key->'generation';
    return null;
end
$$;
-- +goose StatementEnd

create trigger retire_fields after update on turn_items referencing new table as saved old table as replaced
    for each statement execute function aviary_retire_fields();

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
drop function aviary_save_items(uuid, integer[], json[], text[], jsonb[], integer[], integer[], text[], bigint[], bigint[], bytea[], bytea[]);
drop table turn_segments;
drop table turn_items;
drop function aviary_retire_fields();
drop table files;
drop table turn_messages;
drop function aviary_message_files(json);
