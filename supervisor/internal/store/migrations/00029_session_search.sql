-- +goose NO TRANSACTION
-- +goose Up
set lock_timeout = '5s';

-- A literal substring contains every character and adjacent pair of the
-- query, including Korean and punctuation. The exact test removes false
-- positives. The array GIN operator class needs no database extension.
-- +goose StatementBegin
create or replace function aviary_search_keys(value text) returns text[]
language sql immutable strict parallel safe as $$
    select string_to_array(value, null) ||
           array(select substr(value, i, 2) from generate_series(1, length(value) - 1) as i)
$$;
-- +goose StatementEnd

-- A failed concurrent build can leave an invalid index. Drop only this
-- migration's indexes before rebuilding them on a retry.
drop index concurrently if exists sessions_title_search;
-- Keep the expression index non-partial so ANALYZE can estimate how
-- common the search keys are. For a very common term the ordered index
-- can stop after one page instead of sorting all the matches.
create index concurrently sessions_title_search on sessions using gin (aviary_search_keys(lower(title)))
    with (gin_pending_list_limit = 128);
drop index concurrently if exists sessions_title_active;
create index concurrently sessions_title_active on sessions (active_at, id) where title <> '';
drop index concurrently if exists sessions_title_owner_active;
create index concurrently sessions_title_owner_active on sessions (owner_subject, owner_issuer, active_at, id)
    where owner_subject is not null and title <> '';
drop index concurrently if exists agents_name_search;
create index concurrently agents_name_search on agents using gin (aviary_search_keys(lower(name)));
drop index concurrently if exists people_name_search;
create index concurrently people_name_search on people using gin (aviary_search_keys(lower(name)));
drop index concurrently if exists sessions_id_suffix;
create index concurrently sessions_id_suffix on sessions (reverse(id::text) text_pattern_ops);
drop index concurrently if exists sessions_ended_at;
create index concurrently sessions_ended_at on sessions (agent_id, ended_at) where ended_at is not null;
drop index concurrently if exists turns_created_at;
create index concurrently turns_created_at on turns (created_at, session_id);
analyze sessions;
reset lock_timeout;

-- +goose Down
set lock_timeout = '5s';

drop index concurrently if exists turns_created_at;
drop index concurrently if exists sessions_ended_at;
drop index concurrently if exists sessions_id_suffix;
drop index concurrently if exists people_name_search;
drop index concurrently if exists agents_name_search;
drop index concurrently if exists sessions_title_owner_active;
drop index concurrently if exists sessions_title_active;
drop index concurrently if exists sessions_title_search;
drop function if exists aviary_search_keys(text);
reset lock_timeout;
