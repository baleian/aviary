-- +goose Up
-- Model providers: model endpoints, and what the requests to them carry. The
-- values of the headers and the API key are stored in plain text here, or
-- sealed (00006).
create table providers (
    id uuid primary key,
    name text not null,
    -- The base URL of the model endpoint.
    url text not null,
    -- The headers that the requests to the endpoint carry, as a JSON array
    -- of {"name": "...", "value": "..."}. Null if there are none.
    headers jsonb,
    -- Null if the endpoint takes no key.
    api_key text,
    created_at timestamptz not null default now(),
    updated_at timestamptz not null default now()
);

-- MCP servers, whose tools agents use.
create table mcp_servers (
    id uuid primary key,
    name text not null,
    -- 'http' for a server at a URL, over Streamable HTTP, or 'stdio' for a
    -- command that the harness runs in the sandbox.
    transport text not null,
    url text,
    -- The headers that the requests to the server carry, as those of a
    -- provider are kept.
    headers jsonb,
    command text,
    -- The command's arguments, as a JSON array of strings, and its
    -- environment variables, as a JSON object. Null if there are none.
    args jsonb,
    env jsonb,
    created_at timestamptz not null default now(),
    updated_at timestamptz not null default now(),
    check ((transport = 'http' and url is not null and command is null)
        or (transport = 'stdio' and command is not null and url is null))
);

create table agents (
    id uuid primary key,
    name text not null,
    description text not null default '',
    harness text not null,
    -- Given to the agent before every turn, if not empty.
    instructions text not null default '',
    -- The agent's model: a provider and the provider's name for the model.
    -- A deleted agent has no provider.
    provider_id uuid references providers (id),
    model text not null,
    created_at timestamptz not null default now(),
    updated_at timestamptz not null default now(),
    -- Set if the agent is deleted.
    deleted_at timestamptz,
    check (provider_id is not null or deleted_at is not null)
);

-- For listing the agents.
create index agents_listed on agents (created_at, id) where deleted_at is null;
-- For the agents of a provider.
create index agents_provider on agents (provider_id) where provider_id is not null;

-- The MCP servers that an agent uses.
create table agent_mcp_servers (
    agent_id uuid not null references agents (id),
    mcp_server_id uuid not null references mcp_servers (id) on delete cascade,
    primary key (agent_id, mcp_server_id)
);

create index agent_mcp_servers_server on agent_mcp_servers (mcp_server_id);

create table sessions (
    id uuid primary key,
    agent_id uuid not null references agents (id),
    title text not null default '',
    -- The name of the session's sandbox, if it has one.
    sandbox text,
    -- 'awake', 'asleep' or 'lost', if the session has a sandbox.
    sandbox_state text,
    created_at timestamptz not null default now(),
    ended_at timestamptz,
    -- 'expired' if the session expired, or 'agent_deleted' if its agent was
    -- deleted. Null if a caller ended it.
    end_reason text
);

-- For listing the sessions of an agent by ID.
create index sessions_agent on sessions (agent_id, id);
-- For listing the sessions that have a sandbox.
create index sessions_with_sandbox on sessions (id) where sandbox is not null;

-- A turn is a message to a session and the work that the agent does in
-- reply. The table records how the turn runs. What is said in it is not
-- stored.
create table turns (
    id uuid primary key,
    session_id uuid not null references sessions (id),
    seq integer not null,
    state text not null,
    created_at timestamptz not null default now(),
    -- started_at is when the turn's harness was ready for the message. A turn
    -- that ended without it never got that far.
    dispatched_at timestamptz,
    started_at timestamptz,
    cancel_requested_at timestamptz,
    ended_at timestamptz,
    -- Since when the turn waits for a person's answer, if it does, and the
    -- seconds that it waited before.
    waiting_since timestamptz,
    waited double precision not null default 0,
    -- Why the turn ended, as its runner reported it.
    stop_reason text,
    failure_reason text,
    failure_message text,
    -- The token usage as the harness reported it, if it did. Harnesses differ
    -- in what they count.
    total_tokens bigint,
    input_tokens bigint,
    output_tokens bigint,
    thought_tokens bigint,
    cached_read_tokens bigint,
    cached_write_tokens bigint,
    unique (session_id, seq)
);

-- A session has at most one unfinished turn.
create unique index turns_unfinished_per_session on turns (session_id) where ended_at is null;
-- The queue, in dispatch order.
create index turns_queued on turns (created_at, id) where state = 'queued';

-- The oldest schema version that a Supervisor may be built for. Older
-- Supervisors do not start. A migration that removes something that they use
-- raises it.
create table schema_floor (
    -- Restricts the table to one row.
    singleton boolean primary key default true check (singleton),
    version bigint not null
);
insert into schema_floor (version) values (0);

-- +goose Down
drop table schema_floor;
drop table turns;
drop table sessions;
drop table agent_mcp_servers;
drop table agents;
drop table mcp_servers;
drop table providers;
