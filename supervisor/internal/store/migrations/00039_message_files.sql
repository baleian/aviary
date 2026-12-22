-- +goose Up
set local lock_timeout = '5s';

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

alter table turn_messages add column preview_files boolean generated always as
    (case when octet_length(message::text) > 8192 then aviary_message_files(message) end) stored;

-- +goose Down
set local lock_timeout = '5s';
alter table turn_messages drop column preview_files;
drop function aviary_message_files(json);
