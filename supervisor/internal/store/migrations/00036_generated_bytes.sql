-- +goose Up
set local lock_timeout = '5s';

alter table turns add column generated_bytes bigint not null default 0 check (generated_bytes >= 0);

-- +goose Down
set local lock_timeout = '5s';

alter table turns drop column generated_bytes;
