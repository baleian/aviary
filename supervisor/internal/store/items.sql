select turn_id, seq, item, message_id, 0::bigint as start_at
from turn_items where turn_id = any($1::uuid[])
union all
select turn_id, seq, body, '', start_at
from turn_item_parts where turn_id = any($1::uuid[])
order by turn_id, seq, start_at;
