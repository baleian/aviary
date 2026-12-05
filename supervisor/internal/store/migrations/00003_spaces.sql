-- +goose Up
set local lock_timeout = '5s';

-- A space holds agents, model providers and MCP servers, and the sessions of
-- its agents, whose sandboxes are in its atespace. The row of a deleted space
-- stays, so that its atespace's name is not used again.
create table spaces (
    id uuid primary key,
    name text not null,
    -- The atespace of the space's sandboxes. Null for the default space,
    -- whose sandboxes are in the atespace that the installation names.
    atespace text unique,
    created_at timestamptz not null default now(),
    deleted_at timestamptz
);

-- A space that is not deleted has a name of its own.
create unique index spaces_name on spaces (name) where deleted_at is null;

-- The default space has a fixed ID, which is also the default of the
-- columns below, so that the Supervisors of the previous release, which
-- know no spaces, register into it.
insert into spaces (id, name) values ('00000000-0000-0000-0000-000000000001', 'default');

alter table providers
    add column space_id uuid not null default '00000000-0000-0000-0000-000000000001' references spaces (id);
alter table mcp_servers
    add column space_id uuid not null default '00000000-0000-0000-0000-000000000001' references spaces (id);
alter table agents
    add column space_id uuid not null default '00000000-0000-0000-0000-000000000001' references spaces (id);

-- +goose Down
set local lock_timeout = '5s';

alter table agents drop column space_id;
alter table mcp_servers drop column space_id;
alter table providers drop column space_id;
drop table spaces;
