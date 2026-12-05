-- +goose Up
set local lock_timeout = '5s';

-- When everything in a deleted space was gone: its agents, model providers
-- and MCP servers, the sandboxes of its sessions, and its atespace. Until
-- then the Supervisors go on deleting them.
alter table spaces add column emptied_at timestamptz;

-- +goose Down
set local lock_timeout = '5s';

alter table spaces drop column emptied_at;
