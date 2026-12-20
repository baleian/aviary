-- +goose Up
set local lock_timeout = '5s';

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
        item = excluded.item, message_id = excluded.message_id,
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

update schema_floor set version = 33;

-- +goose Down
set local lock_timeout = '5s';

lock table turn_items in access exclusive mode;
-- +goose StatementBegin
do $$
begin
    if exists (select from turn_items where sources <> '{}') then
        raise exception 'cannot remove saved fields';
    end if;
end;
$$;
-- +goose StatementEnd
drop trigger retire_fields on turn_items;
drop function aviary_retire_fields();
drop function aviary_save_items(uuid, integer[], json[], text[], jsonb[], integer[], integer[], text[], bigint[], bigint[], bytea[], bytea[]);
update schema_floor set version = 0;
