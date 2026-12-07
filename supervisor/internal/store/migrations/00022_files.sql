-- +goose Up
set local lock_timeout = '5s';

-- The files of messages: those that a message carried in a part of its own,
-- and those uploaded for a message to name. The object storage keeps their
-- bytes.
create table files (
    id uuid primary key,
    agent_id uuid not null references agents (id),
    name text not null,
    media_type text not null,
    size bigint not null,
    -- Whether a message carried the file, whose bytes the harness then gets
    -- in its prompt, rather than naming it, which puts it in the sandbox.
    carried boolean not null default false,
    -- Who uploaded the file, where callers sign in.
    uploader_issuer text,
    uploader_subject text,
    created_at timestamptz not null default now(),
    -- The turn whose message named the file first.
    turn_id uuid references turns (id)
);

-- For the files that no message names, which are deleted after a while.
create index files_unnamed on files (created_at) where turn_id is null;

-- +goose Down
set local lock_timeout = '5s';

drop table files;
