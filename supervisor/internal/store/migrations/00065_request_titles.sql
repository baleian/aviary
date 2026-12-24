-- +goose Up
set local lock_timeout = '5s';

-- What a request asks leave for, in short. A list of sessions tells it, and
-- the request itself can be as large as the file that a tool is to write.
alter table turn_requests add column tool_kind text, add column title text;
alter table session_questions add column tool_kind text, add column title text;

-- +goose Down
set local lock_timeout = '5s';

alter table session_questions drop column title, drop column tool_kind;
alter table turn_requests drop column title, drop column tool_kind;
