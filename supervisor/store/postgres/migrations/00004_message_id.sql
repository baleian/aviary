-- +goose Up
set local lock_timeout = '5s';
-- The ID that the client gave the turn's message. Null if it gave none.
alter table turns add column message_id text;

-- +goose Down
set local lock_timeout = '5s';
alter table turns drop column message_id;
