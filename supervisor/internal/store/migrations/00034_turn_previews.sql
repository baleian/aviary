-- +goose Up
set local lock_timeout = '5s';

-- Populate missing display values from the first bytes only. Keep the
-- generation and digest so outstanding references survive the migration.
with heads as (
    select i.turn_id, i.seq, f.key, f.value, case
        when (f.value->>'end')::bigint <= 4096 then 4096
        when f.value->>'format' = 'utf8' then 1024 else 0 end as bytes
    from turn_items i cross join lateral jsonb_each(i.sources) f
    where not (f.value ? 'head') and (f.value->>'end')::bigint > 0
), prefixes as (
    select h.turn_id, h.seq, h.key, h.value,
           string_agg(substring(s.body from 1 for (h.bytes-s.start_byte)::int), ''::bytea order by s.start_byte) as body
    from heads h join turn_segments s on s.turn_id=h.turn_id and s.seq=h.seq
        and s.field=h.key and s.generation=(h.value->>'generation')::bigint and s.start_byte<h.bytes
    group by h.turn_id, h.seq, h.key, h.value
)
update turn_items i set sources = i.sources || p.fields from (
    select turn_id, seq, jsonb_object_agg(key, value || jsonb_build_object('head', encode(body,'base64'))) as fields
    from prefixes group by turn_id, seq
) p where i.turn_id=p.turn_id and i.seq=p.seq;

-- Keep the exact serialized bytes. The length check can skip large values
-- without converting a complete JSONB document on every list request.
alter table turn_messages alter column message type json using message::json;

-- The edited data stays in the original message. A preview needs only
-- the target task to keep its surfaces from presenting stale values.
alter table turn_messages
add column preview text generated always as
    (case when octet_length(message::text) > 8192 then left(message -> 'parts' -> 0 ->> 'text', 512) end) stored,
add column surface_task text generated always as (
    case when octet_length(message::text) > 8192 then
        case when length(message #>> '{referenceTaskIds,0}') = 36
              and json_typeof(message #> '{metadata,a2uiRendererDataModel,surfaces}') = 'object'
             then message #>> '{referenceTaskIds,0}' end
    end
) stored;

drop trigger stored_failure on turns;
alter table turns alter column failure_data type json using failure_data::json;
create trigger stored_failure after update of failure_message, failure_data on turns
    for each row when (old.failure_message is distinct from new.failure_message
        or old.failure_data::text is distinct from new.failure_data::text) execute function aviary_detail_size();
-- Message headers contain only the type. Compare the stored header
-- directly: extracting a key would also decode unrelated tool IDs,
-- which can contain escaped NULs that PostgreSQL text cannot hold.
create index turn_last_message on turn_items (turn_id, seq)
    where item::text = '{"type":"message"}';

update schema_floor set version = 34;

-- +goose Down
set local lock_timeout = '5s';

drop index turn_last_message;
alter table turn_messages drop column surface_task, drop column preview;
alter table turn_messages alter column message type jsonb using message::jsonb;
drop trigger stored_failure on turns;
alter table turns alter column failure_data type jsonb using failure_data::jsonb;
create trigger stored_failure after update of failure_message, failure_data on turns
    for each row when (old.failure_message is distinct from new.failure_message
        or old.failure_data is distinct from new.failure_data) execute function aviary_detail_size();
update schema_floor set version = 33;
