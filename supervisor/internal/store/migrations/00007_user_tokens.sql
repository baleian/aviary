-- +goose Up
set local lock_timeout = '5s';

-- How the requests to a model provider or an MCP server are authorized:
-- 'fixed', with the key and headers that are registered, or 'user_token',
-- with the token of the session's owner in place of a key of its own.
alter table providers
    add column auth text not null default 'fixed',
    add constraint providers_auth check (auth in ('fixed', 'user_token')),
    add constraint providers_user_token check (auth = 'fixed' or (api_key is null and api_key_sealed is null));
alter table mcp_servers
    add column auth text not null default 'fixed',
    add constraint mcp_servers_auth check (auth in ('fixed', 'user_token')),
    add constraint mcp_servers_user_token check (auth = 'fixed' or transport = 'http');

-- +goose Down
set local lock_timeout = '5s';

alter table mcp_servers drop column auth;
alter table providers drop column auth;
