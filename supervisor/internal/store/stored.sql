with bodies as (
    select seq, 'messages' as field from turn_items where turn_id = $1 and item::text like '%,"type":"surface"}'
    union all
    select seq, null from (select seq, item from turn_items where turn_id = $1 order by seq desc limit 1) last
    where item::text in ('{"type":"message"}', '{"type":"thought"}')
)
select turn_id, seq, item, message_id, sources, '' as field,
       0::bigint as generation, 0::bigint as start_byte, null::bytea as body, null::bytea as digest
from turn_items where turn_id = $1
union all
select s.turn_id, s.seq, null, '', null, s.field, s.generation, s.start_byte, s.body, s.digest
from bodies b join turn_segments s on s.turn_id = $1 and s.seq = b.seq and s.field = coalesce(b.field, s.field)
order by turn_id, seq, field, start_byte;
