-- +goose Up
set local lock_timeout = '5s';

-- How clients draw the agent, and messages with which a person may begin.
alter table agents
    add column look text not null default '',
    add column examples text[] not null default '{}';

-- +goose Down
set local lock_timeout = '5s';

alter table agents drop column look, drop column examples;
