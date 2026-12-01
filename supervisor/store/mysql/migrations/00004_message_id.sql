-- +goose Up
-- The ID that the client gave the turn's message. Null if it gave none.
alter table turns add column message_id mediumtext, algorithm = instant;

-- +goose Down
alter table turns drop column message_id;
