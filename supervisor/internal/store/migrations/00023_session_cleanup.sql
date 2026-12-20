-- +goose Up

-- A file or the sandbox and snapshot left by a deleted session. The work
-- outlives the records it came from, so there are no foreign keys to them.
create table session_cleanup (
    id bigint generated always as identity primary key,
    session_id uuid not null,
    space_id uuid not null,
    file_id uuid,
    sandbox text,
    snapshot text,
    retry_at timestamptz not null default now(),
    sandbox_uid text,
    constraint session_cleanup_sandbox_identity check (
        (sandbox is null) = (sandbox_uid is null) and sandbox_uid <> ''
    ),
    check ((file_id is not null) <> (sandbox is not null or snapshot is not null))
);

create index session_cleanup_session on session_cleanup (session_id);
create index session_cleanup_retry on session_cleanup (retry_at, id);
create index session_cleanup_space on session_cleanup (space_id) where file_id is null;

-- +goose Down

drop table session_cleanup;
