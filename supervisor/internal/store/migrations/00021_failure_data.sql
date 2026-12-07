-- +goose Up
set local lock_timeout = '5s';

-- What the harness gave with the error that failed a turn, as it gave it.
alter table turns add column failure_data jsonb;

-- +goose Down
set local lock_timeout = '5s';

alter table turns drop column failure_data;
