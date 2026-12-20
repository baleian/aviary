-- +goose Up
set local lock_timeout = '5s';

-- Together with turns_unfinished this covers every turn except successes.
create index turns_unsuccessful on turns (session_id, seq)
    where ended_at is not null and state <> 'completed';

-- +goose Down
set local lock_timeout = '5s';

drop index turns_unsuccessful;
