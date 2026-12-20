-- +goose Up
set local lock_timeout = '5s';

-- A fork copies messages, but only the original turn took the submission.
alter table turn_messages add column submission_key bytea;
create unique index turn_submissions on turn_messages (submission_key)
    where submission_key is not null;

-- +goose Down
set local lock_timeout = '5s';

alter table turn_messages drop column submission_key;
