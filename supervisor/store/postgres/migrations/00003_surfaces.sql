-- +goose Up
set local lock_timeout = '5s';
-- What a request waits for a person to do: 'approval' to choose an option of
-- an approval request, or 'surface' to answer on a surface that the agent
-- drew, for a call of the agent that waits.
alter table approvals add column kind text not null default 'approval';
-- What a person said on the surface: the text, the action of the button that
-- the person pressed, and the data of the surface. Null until then.
alter table approvals add column answer jsonb;
-- What a person did on a surface of an earlier turn, if the message of the
-- turn is that.
alter table turns add column action jsonb;

-- +goose Down
set local lock_timeout = '5s';
alter table turns drop column action;
alter table approvals drop column answer;
alter table approvals drop column kind;
