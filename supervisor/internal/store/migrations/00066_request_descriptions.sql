-- +goose Up
set local lock_timeout = '5s';

-- What the agent says that the call it asks leave for is for, beside its title.
alter table turn_requests add column description text;
alter table session_questions add column description text;

-- +goose Down
set local lock_timeout = '5s';

alter table session_questions drop column description;
alter table turn_requests drop column description;
