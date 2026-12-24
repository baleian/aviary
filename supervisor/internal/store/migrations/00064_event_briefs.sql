-- +goose Up
set local lock_timeout = '5s';

-- What lists show of an event that has more: without long fields and the
-- bytes of media. An event without a brief is short, or older than this.
alter table session_events add column brief bytea;

-- +goose Down
set local lock_timeout = '5s';

alter table session_events drop column brief;
