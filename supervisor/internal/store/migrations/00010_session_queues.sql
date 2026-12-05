-- +goose Up
set local lock_timeout = '5s';

-- A session runs one turn at a time: it has at most one dispatched turn that
-- has not ended, and the messages that come meanwhile wait in the queue, in
-- the order in which they came.
drop index turns_unfinished_per_session;
create unique index turns_dispatched_per_session on turns (session_id) where ended_at is null and state <> 'queued';
-- For the turns that have not ended, in each session in order.
create index turns_unfinished on turns (session_id, seq) where ended_at is null;
-- For when the turns of a session ended.
create index turns_ended on turns (session_id, ended_at);

-- +goose Down
set local lock_timeout = '5s';

-- It fails while a session has more than one unfinished turn.
drop index turns_ended;
drop index turns_unfinished;
drop index turns_dispatched_per_session;
create unique index turns_unfinished_per_session on turns (session_id) where ended_at is null;
