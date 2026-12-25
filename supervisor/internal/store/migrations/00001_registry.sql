-- +goose Up
-- The oldest schema version a Supervisor may target. Raise this before
-- removing anything that an older Supervisor still uses.
create table schema_floor (
    singleton boolean primary key default true check (singleton),
    version bigint not null
);
insert into schema_floor (version) values (1);

-- Keep deleted spaces so their atespace names cannot be reused.
create table spaces (
    id uuid primary key,
    name text not null,
    -- The default space uses the installation's atespace.
    atespace text unique,
    created_at timestamptz not null default now(),
    deleted_at timestamptz,
    -- Set once the space's resources and atespace have been removed.
    emptied_at timestamptz
);

create unique index spaces_name on spaces (name) where deleted_at is null;
insert into spaces (id, name) values ('00000000-0000-0000-0000-000000000001', 'default');

-- The display name comes from the person's latest token.
create table people (
    issuer text not null,
    subject text not null,
    name text not null,
    primary key (issuer, subject)
);

-- With user_token authentication the sender's token supplies the credential.
-- Headers carry a name and one of value, sealed or ref.
create table providers (
    id uuid primary key,
    space_id uuid not null references spaces (id),
    name text not null,
    url text not null,
    auth text not null default 'fixed',
    api_key text,
    api_key_sealed bytea,
    api_key_ref text,
    headers jsonb,
    created_at timestamptz not null default now(),
    updated_at timestamptz not null default now(),

    constraint providers_auth check (auth in ('fixed', 'user_token')),
    constraint providers_one_key check (num_nonnulls(api_key, api_key_sealed, api_key_ref) <= 1),
    constraint providers_user_token check (auth = 'fixed' or num_nonnulls(api_key, api_key_sealed, api_key_ref) = 0)
);

create table mcp_servers (
    id uuid primary key,
    space_id uuid not null references spaces (id),
    name text not null,
    transport text not null,
    -- Over HTTP.
    url text,
    auth text not null default 'fixed',
    headers jsonb,
    -- Over standard input and output, in the sandbox.
    command text,
    args jsonb,
    env jsonb,
    created_at timestamptz not null default now(),
    updated_at timestamptz not null default now(),

    constraint mcp_servers_transport check (
        (transport = 'http' and url is not null and command is null)
        or (transport = 'stdio' and command is not null and url is null)
    ),
    constraint mcp_servers_auth check (auth in ('fixed', 'user_token')),
    constraint mcp_servers_user_token check (auth = 'fixed' or transport = 'http')
);

create table agents (
    id uuid primary key,
    space_id uuid not null references spaces (id),
    name text not null,
    description text not null default '',
    -- How clients draw the agent, and messages with which a person may begin.
    look text not null default '',
    examples text[] not null default '{}',
    harness text not null,
    provider_id uuid references providers (id),
    model text not null,
    instructions text not null default '',
    a2ui boolean not null default false,
    created_at timestamptz not null default now(),
    updated_at timestamptz not null default now(),
    deleted_at timestamptz,

    constraint agents_provided check (provider_id is not null or deleted_at is not null)
);

create index agents_listed on agents (created_at, id) where deleted_at is null;
create index agents_provider on agents (provider_id) where provider_id is not null;

create table agent_mcp_servers (
    agent_id uuid not null references agents (id),
    mcp_server_id uuid not null references mcp_servers (id) on delete cascade,
    primary key (agent_id, mcp_server_id)
);

create index agent_mcp_servers_server on agent_mcp_servers (mcp_server_id);

-- +goose Down
drop table agent_mcp_servers;
drop table agents;
drop table mcp_servers;
drop table providers;
drop table people;
drop table spaces;
drop table schema_floor;
