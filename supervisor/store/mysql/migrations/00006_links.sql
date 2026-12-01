-- +goose Up
-- The files elsewhere that the turn's message names, in order: each with its
-- url, and with its name and media_type if the sender gave them. Null if the
-- message names none.
alter table turns add column links json, algorithm = instant;

-- +goose Down
alter table turns drop column links;
