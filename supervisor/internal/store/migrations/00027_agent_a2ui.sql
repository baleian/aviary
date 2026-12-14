-- +goose Up
set local lock_timeout = '5s';

-- Whether the agent draws A2UI surfaces for the clients that show them.
alter table agents add column a2ui boolean not null default false;

-- +goose Down
set local lock_timeout = '5s';

alter table agents drop column a2ui;
