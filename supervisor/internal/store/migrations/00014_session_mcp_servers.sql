-- +goose Up
set local lock_timeout = '5s';

-- The MCP servers of the session's space that the session turned on or off
-- for its turns, apart from its agent's: a server that it turned on is on
-- although the agent does not use it, and one that it turned off is off
-- although the agent uses it. The rest follow the agent.
create table session_mcp_servers (
    session_id uuid not null references sessions (id) on delete cascade,
    mcp_server_id uuid not null references mcp_servers (id) on delete cascade,
    enabled boolean not null,
    primary key (session_id, mcp_server_id)
);

create index session_mcp_servers_server on session_mcp_servers (mcp_server_id);

-- +goose Down
set local lock_timeout = '5s';

drop table session_mcp_servers;
