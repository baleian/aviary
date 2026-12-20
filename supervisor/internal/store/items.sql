select turn_id, seq, item, message_id, sources, '' as field,
       0::bigint as generation, 0::bigint as start_byte, null::bytea as body, null::bytea as digest
from turn_items where turn_id = any($1::uuid[]) and ($2::int = 0 or seq = $2)
union all
select turn_id, seq, null, '', null, field, generation, start_byte, body, digest
from turn_segments where turn_id = any($1::uuid[]) and ($2::int = 0 or seq = $2)
order by turn_id, seq, field, start_byte;
