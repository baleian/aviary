-- +goose Up
set local lock_timeout = '5s';

-- Whether the record of an ended turn cut a text, which the turn's original
-- in the object storage has whole.
alter table turns add column record_cut boolean not null default false;

-- +goose Down
set local lock_timeout = '5s';

alter table turns drop column record_cut;
