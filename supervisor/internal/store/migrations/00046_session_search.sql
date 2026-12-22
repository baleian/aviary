-- +goose Up
set local lock_timeout = '5s';

-- A literal substring contains every character and adjacent pair of the
-- query, including Korean and punctuation. The exact test removes false
-- positives. The array GIN operator class needs no database extension.
-- +goose StatementBegin
create function aviary_search_keys(value text) returns text[]
language sql immutable strict parallel safe as $$
    select string_to_array(value, null) ||
           array(select substr(value, i, 2) from generate_series(1, length(value) - 1) as i)
$$;
-- +goose StatementEnd

-- Keep the expression index non-partial so ANALYZE can estimate how
-- common the search keys are. For a very common term the ordered index
-- can stop after one page instead of sorting all the matches.
create index sessions_title_search on sessions using gin (aviary_search_keys(lower(title)))
    with (gin_pending_list_limit = 128);
create index sessions_title_active on sessions (active_at, id) where title <> '';
create index sessions_title_owner_active on sessions (owner_subject, owner_issuer, active_at, id)
    where owner_subject is not null and title <> '';
create index agents_name_search on agents using gin (aviary_search_keys(lower(name)));
create index people_name_search on people using gin (aviary_search_keys(lower(name)));
create index sessions_id_suffix on sessions (reverse(id::text) text_pattern_ops);

-- +goose Down
set local lock_timeout = '5s';

drop index sessions_id_suffix;
drop index people_name_search;
drop index agents_name_search;
drop index sessions_title_owner_active;
drop index sessions_title_active;
drop index sessions_title_search;
drop function aviary_search_keys(text);
