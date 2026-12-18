-- +goose Up
set local lock_timeout = '5s';

alter table sessions
    add column sandbox_uid text,
    add constraint sessions_sandbox_identity check (
        (sandbox is null) = (sandbox_uid is null) and sandbox_uid <> ''
    );

alter table session_cleanup
    add column sandbox_uid text,
    add constraint session_cleanup_sandbox_identity check (
        (sandbox is null) = (sandbox_uid is null) and sandbox_uid <> ''
    );

alter table turns
    add column execution_id uuid,
    -- A fork keeps the outcome of the original grant without its identity.
    add column copied_after_grant boolean not null default false,
    add column outcome_unknown boolean not null default false,
    add constraint turns_execution check (
        (state <> 'running' or execution_id is not null)
        and (execution_id is null or (state = 'running' or ended_at is not null)
             and execution_id <> '00000000-0000-0000-0000-000000000000'::uuid)
        and (not copied_after_grant or (ended_at is not null and execution_id is null))
        and (not outcome_unknown or ended_at is not null)
    );

-- +goose Down
set local lock_timeout = '5s';

alter table turns drop column copied_after_grant, drop column outcome_unknown, drop column execution_id;
alter table session_cleanup drop column sandbox_uid;
alter table sessions drop column sandbox_uid;
