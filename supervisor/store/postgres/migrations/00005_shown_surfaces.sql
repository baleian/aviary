-- +goose Up
set local lock_timeout = '5s';
-- Whether the sender of the turn's message shows the surfaces that the agent
-- draws. An agent draws none in a turn whose sender shows none.
alter table turns add column shows_surfaces boolean not null default false;

-- +goose Down
set local lock_timeout = '5s';
alter table turns drop column shows_surfaces;
