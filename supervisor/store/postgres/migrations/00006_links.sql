-- +goose Up
set local lock_timeout = '5s';
-- The files elsewhere that the turn's message names, in order: each with its
-- url, and with its name and media_type if the sender gave them. Null if the
-- message names none.
alter table turns add column links jsonb;

-- +goose Down
set local lock_timeout = '5s';
alter table turns drop column links;
