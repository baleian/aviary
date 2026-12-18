-- +goose Up
set local lock_timeout = '5s';

-- Until when something other than a turn uses the session's sandbox, such as
-- a person's terminal. Until then the sandbox is not idle, and does not sleep
-- to make room.
alter table sessions add column sandbox_used_until timestamptz;

-- +goose Down
set local lock_timeout = '5s';

alter table sessions drop column sandbox_used_until;
