-- +goose Up
set local lock_timeout = '5s';

-- A task can return to working many times. Keep its latest visible
-- transition at the same precision as the timestamp used for pagination.
alter table turns add column status_changed_at timestamptz;

update turns set status_changed_at = date_trunc('milliseconds',
    coalesce(ended_at, cancel_requested_at, waiting_since, dispatched_at, created_at));

alter table turns alter column status_changed_at set default date_trunc('milliseconds', now()),
                  alter column status_changed_at set not null;

create index turns_task_status on turns (session_id, status_changed_at, seq);

-- +goose Down
set local lock_timeout = '5s';

alter table turns drop column status_changed_at;
