-- +goose Up
set local lock_timeout = '5s';

alter table sessions
    add column sandbox_uid text,
    add constraint sessions_sandbox_identity check (
        (sandbox is null) = (sandbox_uid is null) and sandbox_uid <> ''
    ),
    add column sandbox_version bigint not null default 0 check (sandbox_version >= 0),
    add column sandbox_sleep_lease_until timestamptz;

-- +goose Down
set local lock_timeout = '5s';

alter table sessions
    drop column sandbox_sleep_lease_until,
    drop column sandbox_version,
    drop column sandbox_uid;
