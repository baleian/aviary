-- +goose Up
set local lock_timeout = '5s';
-- When the session's sandbox stops being in use apart from its turns, as
-- while its files are read: in the future while the use lasts. Null if it
-- was never used so.
alter table sessions add column sandbox_used_at timestamptz;

-- +goose Down
set local lock_timeout = '5s';
alter table sessions drop column sandbox_used_at;
