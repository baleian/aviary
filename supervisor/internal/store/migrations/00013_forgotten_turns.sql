-- +goose Up
set local lock_timeout = '5s';

-- When the Supervisor learned that the agent of a turn's session no longer
-- remembers the turn, as when the session's sandbox went back to an earlier
-- snapshot, and, for a turn that the agent remembers up to an approval
-- request, that request's ID.
alter table turns
    add column forgotten_at timestamptz,
    add column forgotten_after text;

-- +goose Down
set local lock_timeout = '5s';

alter table turns
    drop column forgotten_at,
    drop column forgotten_after;
