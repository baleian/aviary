-- Only send the values that fit on this page. Rows beyond the byte
-- budget tell the caller where to continue, without transferring the rest.
select k.n, i.seq,
       case when i.used <= $4 then i.item end,
       case when i.used <= $4 then i.message_id else '' end,
       case when i.used <= $4 then i.manifest end
from unnest($1::uuid[]) with ordinality k(id,n)
cross join lateral (
    select page.*, sum(octet_length(item::text) + octet_length(message_id) + octet_length(manifest))
                   over (order by seq) as used
    from (
        select seq, item, message_id, sources::text as manifest
        from turn_items where turn_id=k.id and seq>$2
        order by seq limit $3
    ) page
) i
order by k.n, i.seq;
