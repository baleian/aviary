-- +goose Up
-- When the session's sandbox stops being in use apart from its turns, as
-- while its files are read: in the future while the use lasts. Null if it
-- was never used so.
alter table sessions add column sandbox_used_at datetime(6), algorithm = instant;

-- +goose Down
alter table sessions drop column sandbox_used_at;
