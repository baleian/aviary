-- +goose Up
create table sessions (
    id uuid primary key,
    agent_id uuid not null references agents (id),
    owner_issuer text,
    owner_subject text,
    title text not null default '',
    created_at timestamptz not null default now(),
    active_at timestamptz not null default now(),
    ended_at timestamptz,
    end_reason text,

    -- The chain of sessions opened by agents. A client starts at depth zero.
    parent_id uuid references sessions (id),
    root_id uuid references sessions (id),
    depth integer not null default 0,
    forked_from uuid references sessions (id) on delete set null,

    sandbox text,
    sandbox_uid text,
    sandbox_state text,
    sandbox_version bigint not null default 0 check (sandbox_version >= 0),
    -- Workspace users can keep the sandbox awake between turns.
    sandbox_used_until timestamptz,
    sandbox_sleep_lease_until timestamptz,
    snapshot text,
    snapshot_until timestamptz,

    -- Totals for ended turns. Optional counts stay null until first reported.
    total_tokens bigint not null default 0,
    input_tokens bigint not null default 0,
    output_tokens bigint not null default 0,
    thought_tokens bigint,
    cached_read_tokens bigint,
    cached_write_tokens bigint,

    constraint sessions_sandbox_identity check (
        (sandbox is null) = (sandbox_uid is null) and sandbox_uid <> ''
    )
);

create index sessions_agent on sessions (agent_id, id);
create index sessions_active on sessions (agent_id, active_at, id);
create index sessions_open on sessions (agent_id, id) where ended_at is null;
create index sessions_open_active on sessions (agent_id, active_at, id) where ended_at is null;
create index sessions_ended_at on sessions (agent_id, ended_at) where ended_at is not null;
create index sessions_owner on sessions (agent_id, owner_subject, owner_issuer, id) where owner_subject is not null;
create index sessions_owner_active on sessions (agent_id, owner_subject, owner_issuer, active_at, id)
    where owner_subject is not null;
create index sessions_parent on sessions (parent_id) where parent_id is not null;
create index sessions_root on sessions (root_id) where root_id is not null;
create index sessions_forked_from on sessions (forked_from) where forked_from is not null;
create index sessions_with_sandbox on sessions (id) where sandbox is not null;
create index sessions_snapshot_until on sessions (snapshot_until) where snapshot is not null;

-- Only overrides of the agent's server selection have a row here.
create table session_mcp_servers (
    session_id uuid not null references sessions (id) on delete cascade,
    mcp_server_id uuid not null references mcp_servers (id) on delete cascade,
    enabled boolean not null,
    primary key (session_id, mcp_server_id)
);

create index session_mcp_servers_server on session_mcp_servers (mcp_server_id);

-- Cleanup outlives the session and its files, so it has no foreign keys.
create table session_cleanup (
    id bigint generated always as identity primary key,
    session_id uuid not null,
    space_id uuid not null,
    file_id uuid,
    sandbox text,
    sandbox_uid text,
    snapshot text,
    -- A lost CreateActor reply leaves the fork's source tag as evidence.
    -- Only snapshot authorizes deleting a tag.
    fork_source text,
    retry_at timestamptz not null default now(),

    constraint session_cleanup_sandbox_identity check (
        (sandbox is null) = (sandbox_uid is null) and sandbox_uid <> ''
    ),
    constraint session_cleanup_target check (
        (file_id is not null) <> (sandbox is not null or snapshot is not null or fork_source is not null)
        and (fork_source is null or (fork_source <> '' and sandbox is null))
    )
);

create index session_cleanup_session on session_cleanup (session_id);
create index session_cleanup_retry on session_cleanup (retry_at, id);
create index session_cleanup_space on session_cleanup (space_id) where file_id is null;

-- +goose Down
set local lock_timeout = '5s';

drop table session_cleanup;
drop table session_mcp_servers;
drop table sessions;
