-- +goose Up
set local lock_timeout = '5s';

-- The runner's event number orders requests and their resolution across
-- followers. The request ID identifies the wait in the log of answers.
alter table turns add column waiting_event bigint, add column waiting_request text;

-- +goose Down
set local lock_timeout = '5s';

alter table turns drop column waiting_event, drop column waiting_request;
