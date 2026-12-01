-- +goose Up
-- Whether the sender of the turn's message shows the surfaces that the agent
-- draws. An agent draws none in a turn whose sender shows none.
alter table turns add column shows_surfaces boolean not null default false, algorithm = instant;

-- +goose Down
alter table turns drop column shows_surfaces;
