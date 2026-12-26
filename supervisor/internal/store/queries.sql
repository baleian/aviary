-- name: CreateProvider :one
insert into providers (id, space_id, name, url, headers, api_key, api_key_sealed, api_key_ref, auth)
values (@id, @space_id, @name, @url, sqlc.narg(headers), sqlc.narg(api_key), sqlc.narg(api_key_sealed), sqlc.narg(api_key_ref), @auth)
returning *;

-- name: GetProvider :one
select * from providers where id = @id;

-- name: ListProviders :many
-- Lists the providers of the space, or of every space if it is null.
select * from providers
where sqlc.narg(space_id)::uuid is null or space_id = sqlc.narg(space_id)
order by created_at, id;

-- name: ReplaceProvider :one
-- Returns no row if the provider does not exist, or if @if_updated_at is not
-- null and the provider was last updated at another time.
update providers set name = @name, url = @url, headers = sqlc.narg(headers), api_key = sqlc.narg(api_key),
       api_key_sealed = sqlc.narg(api_key_sealed), api_key_ref = sqlc.narg(api_key_ref), auth = @auth, updated_at = now()
where id = @id and (sqlc.narg(if_updated_at)::timestamptz is null or updated_at = sqlc.narg(if_updated_at))
returning *;

-- name: DeleteProvider :execrows
delete from providers where id = @id;

-- name: CreateMcpServer :one
insert into mcp_servers (id, space_id, name, transport, url, headers, command, args, env, auth)
values (@id, @space_id, @name, @transport, sqlc.narg(url), sqlc.narg(headers), sqlc.narg(command), sqlc.narg(args),
        sqlc.narg(env), @auth)
returning *;

-- name: GetMcpServer :one
select * from mcp_servers where id = @id;

-- name: ListMcpServers :many
-- Lists the MCP servers of the space, or of every space if it is null.
select * from mcp_servers
where sqlc.narg(space_id)::uuid is null or space_id = sqlc.narg(space_id)
order by created_at, id;

-- name: ReplaceMcpServer :one
-- Returns no row if the server does not exist, or if @if_updated_at is not
-- null and the server was last updated at another time.
update mcp_servers set name = @name, transport = @transport, url = sqlc.narg(url), headers = sqlc.narg(headers),
       command = sqlc.narg(command), args = sqlc.narg(args), env = sqlc.narg(env), auth = @auth, updated_at = now()
where id = @id and (sqlc.narg(if_updated_at)::timestamptz is null or updated_at = sqlc.narg(if_updated_at))
returning *;

-- name: DeleteMcpServer :execrows
delete from mcp_servers where id = @id;

-- name: CreateAgent :one
insert into agents (id, space_id, name, description, harness, instructions, provider_id, model, a2ui, look, examples)
values (@id, @space_id, @name, @description, @harness, @instructions, @provider_id::uuid, @model, @a2ui, @look,
        coalesce(@examples::text[], '{}'))
returning *;

-- name: GetAgent :one
select * from agents where id = @id;

-- name: ListAgents :many
-- Lists the agents of the space, or of every space if it is null.
select * from agents
where deleted_at is null and (sqlc.narg(space_id)::uuid is null or space_id = sqlc.narg(space_id))
order by created_at, id;

-- name: SessionAgentIDs :many
-- A list and its statistics need only the IDs, without agent settings.
select id from agents where deleted_at is null and space_id = @space_id
    and (@selected::uuid[] is null or id = any(@selected::uuid[]));

-- name: ReplaceAgent :one
-- Returns no row if the agent does not exist or is deleted, or if
-- @if_updated_at is not null and the agent was last updated at another time.
update agents set name = @name, description = @description, instructions = @instructions,
       provider_id = @provider_id::uuid, model = @model, a2ui = @a2ui, look = @look,
       examples = coalesce(@examples::text[], '{}'), updated_at = now()
where id = @id and deleted_at is null
  and (sqlc.narg(if_updated_at)::timestamptz is null or updated_at = sqlc.narg(if_updated_at))
returning *;

-- name: LockAgent :one
-- Locks the agent until the transaction ends, so that it gets no session
-- meanwhile.
select * from agents where id = @id for update;

-- name: LockAgentSessions :many
-- Locks the agent's sessions that have not ended until the transaction ends,
-- so that none of them accepts a message meanwhile.
select id from sessions where agent_id = @agent_id and ended_at is null for update;

-- name: IsAgentBusy :one
-- Reports whether a session of the agent has an unfinished turn, as
-- EndSession counts them.
select exists (select 1 from turns join sessions on sessions.id = turns.session_id
               where sessions.agent_id = @agent_id and turns.ended_at is null
                 and not (turns.failure_reason is not null and turns.control_deadline <= now()));

-- name: EndAgentSessions :many
update sessions set ended_at = now(), end_reason = 'agent_deleted'
where agent_id = @agent_id and ended_at is null
returning *;

-- name: DeleteAgent :one
update agents set deleted_at = now(), provider_id = null where id = @id returning *;

-- name: ListAgentMcpServers :many
-- Returns the MCP servers of the agents, with their names, in the order of
-- the servers.
select agent_mcp_servers.agent_id, agent_mcp_servers.mcp_server_id, mcp_servers.name
from agent_mcp_servers join mcp_servers on mcp_servers.id = agent_mcp_servers.mcp_server_id
where agent_mcp_servers.agent_id = any(@agent_ids::uuid[])
order by mcp_servers.created_at, mcp_servers.id;

-- name: CountOpenSessions :many
-- Counts the sessions of each of the agents that have not ended. An agent
-- without such sessions has no row.
select agent_id, count(*)::integer as sessions from sessions
where agent_id = any(@agent_ids::uuid[]) and ended_at is null
group by agent_id;

-- name: GetAgentUsage :one
select total_tokens, input_tokens, output_tokens, thought_tokens, cached_read_tokens, cached_write_tokens
from agent_usage where agent_id = @agent_id;

-- name: ClearAgentMcpServers :exec
delete from agent_mcp_servers where agent_id = @agent_id;

-- name: AddAgentMcpServer :exec
insert into agent_mcp_servers (agent_id, mcp_server_id) values (@agent_id, @mcp_server_id);

-- name: CreateSession :one
-- Returns no row if the agent does not exist or is deleted. It takes the key
-- share lock that the insert takes anyway, but before reading the agent, so
-- that an agent being deleted is read as deleted.
insert into sessions (id, agent_id, title, parent_id, root_id, depth, owner_issuer, owner_subject)
select @id::uuid, agents.id, @title::text, sqlc.narg(parent_id)::uuid, sqlc.narg(root_id)::uuid, @depth::integer,
       sqlc.narg(owner_issuer)::text, sqlc.narg(owner_subject)::text
from agents
where agents.id = @agent_id and agents.deleted_at is null
for key share
returning *;

-- name: GetSession :one
select * from sessions where id = @id;

-- name: SpaceSessions :many
-- Returns those of the sessions that are of the space, newest first, also of
-- agents that were deleted.
select sessions.* from sessions join agents on agents.id = sessions.agent_id
where sessions.id = any(@ids::uuid[]) and agents.space_id = @space_id
order by sessions.id desc;

-- name: SetSessionTitle :exec
update sessions set title = @title where id = @id;

-- name: SetSandbox :execrows
update sessions set sandbox = @name::text, sandbox_uid = @uid::text, sandbox_state = 'asleep'
where id = @id and sandbox is null and ended_at is null;

-- name: ClearSandbox :execrows
update sessions set sandbox = null, sandbox_uid = null, sandbox_state = null,
    sandbox_version = 0, sandbox_used_until = null, sandbox_sleep_lease_until = null
where sessions.id = @id and sandbox = @name::text and sandbox_uid = @uid::text
  and not exists (select 1 from turns where session_id = sessions.id and state = 'running' and ended_at is null);

-- name: SetSandboxState :exec
-- Even a wake that leaves the displayed state unchanged can supersede
-- a suspension whose response is still in flight.
update sessions set sandbox_state = @state::text, sandbox_version = @version::bigint
where id = @id and sandbox_uid = @uid::text and sandbox_version < @version::bigint
  and sandbox_state <> 'lost';

-- name: LoseSandbox :exec
-- A deleted actor has no version to compare. Its UID cannot return.
update sessions set sandbox_state = 'lost'
where id = @id and sandbox_uid = @uid::text and sandbox_state <> 'lost';

-- name: CountSandboxes :many
-- Counts the sandboxes of the sessions that have not ended, by state.
select sandbox_state as state, count(*) as sandboxes from sessions
where sandbox is not null and ended_at is null
group by sandbox_state;

-- name: ListSessionMcpServers :many
-- Returns the MCP servers on for the next turns of the sessions that have not
-- ended: the servers of each session's agent that the session did not turn
-- off, and those that it turned on, in the order of the servers.
select sessions.id as session_id, mcp_servers.id, mcp_servers.name
from sessions
join mcp_servers on mcp_servers.id in (
    select agent_mcp_servers.mcp_server_id from agent_mcp_servers
    where agent_mcp_servers.agent_id = sessions.agent_id
    union all
    select session_mcp_servers.mcp_server_id from session_mcp_servers
    where session_mcp_servers.session_id = sessions.id and session_mcp_servers.enabled
)
where sessions.id = any(@session_ids::uuid[]) and sessions.ended_at is null
  and not exists (
    select from session_mcp_servers
    where session_mcp_servers.session_id = sessions.id and session_mcp_servers.mcp_server_id = mcp_servers.id
      and not session_mcp_servers.enabled
  )
order by sessions.id, mcp_servers.created_at, mcp_servers.id;

-- name: SessionMcpServerBound :one
-- Returns whether the session's agent uses the MCP server, if the server is
-- in the agent's space.
select exists (
    select from agent_mcp_servers
    where agent_mcp_servers.agent_id = sessions.agent_id and agent_mcp_servers.mcp_server_id = mcp_servers.id
) as bound
from sessions
join agents on agents.id = sessions.agent_id
join mcp_servers on mcp_servers.space_id = agents.space_id
where sessions.id = @session_id and mcp_servers.id = @mcp_server_id;

-- name: SetSessionMcpServer :exec
insert into session_mcp_servers (session_id, mcp_server_id, enabled)
values (@session_id, @mcp_server_id, @enabled)
on conflict (session_id, mcp_server_id) do update set enabled = excluded.enabled;

-- name: ClearSessionMcpServer :exec
delete from session_mcp_servers where session_id = @session_id and mcp_server_id = @mcp_server_id;

-- name: ClearSessionMcpServers :exec
delete from session_mcp_servers where session_id = @session_id;

-- name: LockSession :one
-- Locks the session until the transaction ends, so that no message is
-- accepted and no other transaction ends it meanwhile.
select * from sessions where id = @id for update;

-- name: EndSession :one
-- Ends the session unless it has an unfinished turn. A quarantined one does
-- not count: it ends once the session's sandbox is gone. An empty reason is
-- stored as null.
update sessions set ended_at = now(), end_reason = nullif(sqlc.arg(reason)::text, '')
where sessions.id = @id
  and not exists (select 1 from turns where turns.session_id = sessions.id and turns.ended_at is null
                  and not (turns.failure_reason is not null and turns.control_deadline <= now()))
returning *;

-- name: ListSessions :many
-- Lists the sessions of the agents with IDs below @before, newest first: IDs
-- increase with creation time. The sessions of each agent are read from an
-- index, no more of them than the page holds.
select listed.* from unnest(@agent_ids::uuid[]) as agent(id)
cross join lateral (select * from sessions where sessions.agent_id = agent.id and sessions.id < @before
                    and (sqlc.narg(called)::boolean is null or (sessions.depth > 0) = sqlc.narg(called))
                    order by sessions.id desc limit @count) as listed
order by listed.id desc limit @count;

-- name: ListOwnedSessions :many
-- Lists the owner's sessions of the agents with IDs below @before, newest
-- first, as ListSessions does.
select listed.* from unnest(@agent_ids::uuid[]) as agent(id)
cross join lateral (select * from sessions where sessions.agent_id = agent.id and sessions.owner_subject = @owner_subject
                    and sessions.owner_issuer = @owner_issuer and sessions.id < @before
                    and (sqlc.narg(called)::boolean is null or (sessions.depth > 0) = sqlc.narg(called))
                    order by sessions.id desc limit @count) as listed
order by listed.id desc limit @count;

-- name: ListActiveSessions :many
-- Lists the sessions of the agents that come after (@active_before, @before)
-- in the order of (active_at, id), the latest active first, as ListSessions
-- does.
select listed.* from unnest(@agent_ids::uuid[]) as agent(id)
cross join lateral (select * from sessions where sessions.agent_id = agent.id
                    and (sessions.active_at, sessions.id) < (@active_before::timestamptz, @before::uuid)
                    and (sqlc.narg(called)::boolean is null or (sessions.depth > 0) = sqlc.narg(called))
                    order by sessions.active_at desc, sessions.id desc limit @count) as listed
order by listed.active_at desc, listed.id desc limit @count;

-- name: ListOwnedActiveSessions :many
-- Lists the owner's sessions of the agents as ListActiveSessions does.
select listed.* from unnest(@agent_ids::uuid[]) as agent(id)
cross join lateral (select * from sessions where sessions.agent_id = agent.id and sessions.owner_subject = @owner_subject
                    and sessions.owner_issuer = @owner_issuer
                    and (sessions.active_at, sessions.id) < (@active_before::timestamptz, @before::uuid)
                    and (sqlc.narg(called)::boolean is null or (sessions.depth > 0) = sqlc.narg(called))
                    order by sessions.active_at desc, sessions.id desc limit @count) as listed
order by listed.active_at desc, listed.id desc limit @count;

-- name: ListOpenSessions :many
-- Lists the sessions of the agents that have not ended, as ListSessions
-- does, and only the owner's if one is given. They are read from an index of
-- the sessions that have not ended, however many have.
select listed.* from unnest(@agent_ids::uuid[]) as agent(id)
cross join lateral (select * from sessions where sessions.agent_id = agent.id and sessions.ended_at is null
                    and sessions.id < @before
                    and (sqlc.narg(owner_subject)::text is null
                         or (sessions.owner_subject = sqlc.narg(owner_subject) and sessions.owner_issuer = sqlc.narg(owner_issuer)))
                    and (sqlc.narg(called)::boolean is null or (sessions.depth > 0) = sqlc.narg(called))
                    order by sessions.id desc limit @count) as listed
order by listed.id desc limit @count;

-- name: ListOpenActiveSessions :many
-- Lists the sessions of the agents that have not ended, as
-- ListActiveSessions does, and only the owner's if one is given.
select listed.* from unnest(@agent_ids::uuid[]) as agent(id)
cross join lateral (select * from sessions where sessions.agent_id = agent.id and sessions.ended_at is null
                    and (sessions.active_at, sessions.id) < (@active_before::timestamptz, @before::uuid)
                    and (sqlc.narg(owner_subject)::text is null
                         or (sessions.owner_subject = sqlc.narg(owner_subject) and sessions.owner_issuer = sqlc.narg(owner_issuer)))
                    and (sqlc.narg(called)::boolean is null or (sessions.depth > 0) = sqlc.narg(called))
                    order by sessions.active_at desc, sessions.id desc limit @count) as listed
order by listed.active_at desc, listed.id desc limit @count;

-- name: ListEndedSessions :many
-- Lists the sessions of the agents that have ended, as ListSessions does.
select listed.* from unnest(@agent_ids::uuid[]) as agent(id)
cross join lateral (select * from sessions where sessions.agent_id = agent.id and sessions.ended_at is not null
                    and sessions.id < @before
                    and (sqlc.narg(called)::boolean is null or (sessions.depth > 0) = sqlc.narg(called))
                    order by sessions.id desc limit @count) as listed
order by listed.id desc limit @count;

-- name: ListOwnedEndedSessions :many
-- Lists the owner's sessions of the agents that have ended, as
-- ListOwnedSessions does.
select listed.* from unnest(@agent_ids::uuid[]) as agent(id)
cross join lateral (select * from sessions where sessions.agent_id = agent.id and sessions.owner_subject = @owner_subject
                    and sessions.owner_issuer = @owner_issuer and sessions.ended_at is not null and sessions.id < @before
                    and (sqlc.narg(called)::boolean is null or (sessions.depth > 0) = sqlc.narg(called))
                    order by sessions.id desc limit @count) as listed
order by listed.id desc limit @count;

-- name: ListEndedActiveSessions :many
-- Lists the sessions of the agents that have ended, as ListActiveSessions
-- does.
select listed.* from unnest(@agent_ids::uuid[]) as agent(id)
cross join lateral (select * from sessions where sessions.agent_id = agent.id and sessions.ended_at is not null
                    and (sessions.active_at, sessions.id) < (@active_before::timestamptz, @before::uuid)
                    and (sqlc.narg(called)::boolean is null or (sessions.depth > 0) = sqlc.narg(called))
                    order by sessions.active_at desc, sessions.id desc limit @count) as listed
order by listed.active_at desc, listed.id desc limit @count;

-- name: ListOwnedEndedActiveSessions :many
-- Lists the owner's sessions of the agents that have ended, as
-- ListOwnedActiveSessions does.
select listed.* from unnest(@agent_ids::uuid[]) as agent(id)
cross join lateral (select * from sessions where sessions.agent_id = agent.id and sessions.owner_subject = @owner_subject
                    and sessions.owner_issuer = @owner_issuer and sessions.ended_at is not null
                    and (sessions.active_at, sessions.id) < (@active_before::timestamptz, @before::uuid)
                    and (sqlc.narg(called)::boolean is null or (sessions.depth > 0) = sqlc.narg(called))
                    order by sessions.active_at desc, sessions.id desc limit @count) as listed
order by listed.active_at desc, listed.id desc limit @count;

-- name: ListSessionsByStatus :many
-- Take at most one page per agent and status using the activity index.
-- Only the final page needs full session records. An idle session is in the
-- background instead while work goes on there.
select s.* from (
    select part.* from unnest(@agent_ids::uuid[]) as agent(id)
    cross join (select distinct unnest(@statuses::text[]) as status) as wanted
    cross join lateral (
        select st.session_id, st.active_at from session_status st
        where st.agent_id = agent.id
          and st.status = case wanted.status when 'background' then 'idle' else wanted.status end
          and (st.status <> 'idle' or (wanted.status = 'background')
               = (st.session_id in (select w.session_id from session_work w where w.ended_at is null)))
          and (not @ownerless::boolean or st.owner_subject is null)
          and (sqlc.narg(owner_subject)::text is null
               or (st.owner_subject = sqlc.narg(owner_subject) and st.owner_issuer = sqlc.narg(owner_issuer)))
          and (sqlc.narg(called)::boolean is null
               or (select s.depth > 0 from sessions s where s.id = st.session_id) = sqlc.narg(called))
          -- With a status selected, search just that part of the open list.
          and (@search::text = '' or st.session_id in (
              select s.id from sessions s
              where s.id = st.session_id and (
                  strpos(lower(s.title), lower(@search)) > 0
                  or right(s.id::text, length(@search)) = lower(@search)
                  or s.agent_id in (select id from agents where strpos(lower(name), lower(@search)) > 0)
                  or (s.owner_issuer, s.owner_subject) in
                     (select issuer, subject from people where strpos(lower(name), lower(@search)) > 0))))
          and (case when @active::boolean then (st.active_at, st.session_id) < (@active_before::timestamptz, @before::uuid)
                    else st.session_id < @before end)
        order by case when @active::boolean then st.active_at end desc, st.session_id desc limit @count
    ) part
    order by case when @active::boolean then part.active_at end desc, part.session_id desc limit @count
) page join sessions s on s.id = page.session_id
order by case when @active::boolean then page.active_at end desc, page.session_id desc;

-- name: ListWaitingSessions :many
-- Lists the sessions of the agents that wait for an answer and come after
-- (@waiting_after, @after) in the order of (waiting_since, id), the longest
-- waiting first. Reads and searches as ListSessionsByStatus does.
select sqlc.embed(sessions), page.waiting_since from (
    select part.* from unnest(@agent_ids::uuid[]) as agent(id)
    cross join lateral (
        select st.session_id, st.waiting_since from session_status st
        where st.agent_id = agent.id and st.status = 'waiting'
          and (not @ownerless::boolean or st.owner_subject is null)
          and (sqlc.narg(owner_subject)::text is null
               or (st.owner_subject = sqlc.narg(owner_subject) and st.owner_issuer = sqlc.narg(owner_issuer)))
          and (sqlc.narg(called)::boolean is null
               or (select s.depth > 0 from sessions s where s.id = st.session_id) = sqlc.narg(called))
          and (@search::text = '' or st.session_id in (
              select s.id from sessions s
              where s.id = st.session_id and (
                  strpos(lower(s.title), lower(@search)) > 0
                  or right(s.id::text, length(@search)) = lower(@search)
                  or s.agent_id in (select id from agents where strpos(lower(name), lower(@search)) > 0)
                  or (s.owner_issuer, s.owner_subject) in
                     (select issuer, subject from people where strpos(lower(name), lower(@search)) > 0))))
          and (st.waiting_since, st.session_id) > (@waiting_after::timestamptz, @after::uuid)
        order by st.waiting_since, st.session_id limit @count
    ) part
    order by part.waiting_since, part.session_id limit @count
) page join sessions on sessions.id = page.session_id
order by page.waiting_since, page.session_id;

-- name: ListSortedSessions :many
-- Lists the sessions of the agents that come after the one of the cursor in
-- an order that is asked for now and then. By tokens, it is that of
-- (tokens, id), the most first: all that the session took but those that the
-- model read again from its cache. Else it is that of (active_at, id), the
-- longest inactive first. A page sorts all that the filters leave, so that no
-- index is written for it as a turn ends. It reads the open sessions of the
-- agents, those that have ended, or both, each from an index of its own.
-- Filters as ListSessionsByStatus does.
select s.* from (
    select scoped.id, scoped.tokens, scoped.active_at from (
        select o.id, o.agent_id, o.title, o.owner_issuer, o.owner_subject, o.depth, o.active_at,
               o.total_tokens - coalesce(o.cached_read_tokens, 0) as tokens
        from sessions o where @open::boolean and o.agent_id = any(@agent_ids::uuid[]) and o.ended_at is null
        union all
        select e.id, e.agent_id, e.title, e.owner_issuer, e.owner_subject, e.depth, e.active_at,
               e.total_tokens - coalesce(e.cached_read_tokens, 0)
        from sessions e where @ended::boolean and e.agent_id = any(@agent_ids::uuid[]) and e.ended_at is not null
    ) scoped
    where (case when @by_tokens::boolean then (scoped.tokens, scoped.id) < (@tokens_before::bigint, @cursor_id::uuid)
                else (scoped.active_at, scoped.id) > (@active_after::timestamptz, @cursor_id) end)
      and (sqlc.narg(called)::boolean is null or (scoped.depth > 0) = sqlc.narg(called))
      and (not @ownerless::boolean or scoped.owner_subject is null)
      and (sqlc.narg(owner_subject)::text is null
           or (scoped.owner_subject = sqlc.narg(owner_subject)::text and scoped.owner_issuer = sqlc.narg(owner_issuer)::text))
      and (coalesce(cardinality(@statuses::text[]), 0) = 0 or scoped.id in (
          select st.session_id from session_status st
          where case when st.status = 'idle' and st.session_id in (select w.session_id from session_work w where w.ended_at is null)
                     then 'background' else st.status end = any(@statuses)))
      and (@search::text = ''
           or strpos(lower(scoped.title), lower(@search)) > 0
           or right(scoped.id::text, length(@search)) = lower(@search)
           or scoped.agent_id in (select id from agents where strpos(lower(name), lower(@search)) > 0)
           or (scoped.owner_issuer, scoped.owner_subject) in
              (select issuer, subject from people where strpos(lower(name), lower(@search)) > 0))
    order by case when @by_tokens then scoped.tokens end desc, case when @by_tokens then scoped.id end desc,
             scoped.active_at, scoped.id limit @count
) page join sessions s on s.id = page.id
order by case when @by_tokens then page.tokens end desc, case when @by_tokens then page.id end desc,
         page.active_at, page.id;

-- name: FindSessions :many
-- Give each kind of match its own index path. UNION counts a session
-- matching more than one field once. Each branch has the same cursor
-- and order, so rows beyond its first page cannot reach the final page.
with scoped as not materialized (
    select s.id, s.title, s.agent_id, s.owner_issuer, s.owner_subject, s.active_at
    from sessions s
    where s.agent_id = any(@agent_ids::uuid[])
      and (sqlc.narg(owner_subject)::text is null
           or (s.owner_subject = sqlc.narg(owner_subject) and s.owner_issuer = sqlc.narg(owner_issuer)))
      and (sqlc.narg(ended)::boolean is null or (s.ended_at is not null) = sqlc.narg(ended))
      and (sqlc.narg(called)::boolean is null or (s.depth > 0) = sqlc.narg(called))
      and (case when @active::boolean then (s.active_at, s.id) < (@active_before::timestamptz, @before::uuid)
                else s.id < @before end)
), matches as (
    (select id, active_at from scoped
     where title <> '' and aviary_search_keys(lower(title)) @> aviary_search_keys(left(lower(@search::text), 200))
       and strpos(lower(title), lower(@search)) > 0
     order by case when @active::boolean then active_at end desc, id desc limit @count)
    union
    select id, active_at from scoped where id = sqlc.narg(full_id)::uuid
    union
    (select id, active_at from scoped
     where @search ~ '^[0-9a-fA-F-]{1,35}$' and reverse(id::text) like reverse(lower(@search)) || '%'
     order by case when @active::boolean then active_at end desc, id desc limit @count)
    union
    (select s.id, s.active_at from scoped s join agents a on a.id = s.agent_id
     where aviary_search_keys(lower(a.name)) @> aviary_search_keys(left(lower(@search), 200))
       and strpos(lower(a.name), lower(@search)) > 0
     order by case when @active::boolean then s.active_at end desc, s.id desc limit @count)
    union
    (select s.id, s.active_at from scoped s join people p on p.issuer = s.owner_issuer and p.subject = s.owner_subject
     where aviary_search_keys(lower(p.name)) @> aviary_search_keys(left(lower(@search), 200))
       and strpos(lower(p.name), lower(@search)) > 0
     order by case when @active::boolean then s.active_at end desc, s.id desc limit @count)
), page as (
    select m.id, m.active_at from matches m
    order by case when @active::boolean then m.active_at end desc, m.id desc limit @count
)
select s.* from page join sessions s on s.id = page.id
order by case when @active::boolean then page.active_at end desc, page.id desc;

-- name: RecentSessions :many
-- Read just the heads of the activity indexes. Look up the status only
-- for rows in the preview. A quiet agent still gets its entire preview.
select recent.id, recent.agent_id, recent.title, recent.active_at,
       (case when recent.ended_at is not null then 'ended'
             when st.status = 'idle' and exists (select from session_work w where w.session_id = recent.id and w.ended_at is null)
             then 'background' else coalesce(st.status, 'unknown') end)::text as status,
       coalesce(st.status = 'waiting' and coalesce(st.owner_subject, '') = @subject::text
           and coalesce(st.owner_issuer, '') = @issuer::text, false)::boolean as needs_response
from unnest(@agent_ids::uuid[]) as agent(id)
cross join lateral (
    select s.id, s.agent_id, s.title, s.active_at, s.ended_at from sessions s
    where s.agent_id = agent.id and (not @mine::boolean or (s.owner_issuer = @issuer::text and s.owner_subject = @subject::text))
    order by s.active_at desc, s.id desc limit @per_agent
) recent
left join session_status st on st.session_id = recent.id
order by recent.agent_id, recent.active_at desc, recent.id desc;

-- name: SessionStats :many
-- The current counts and the latest activity of each agent, including those
-- with no sessions, and how many sessions ended in the period, if any.
with working as (
    -- Look up each of the few sessions with work that goes on, where a join
    -- could read all that are open.
    select st.agent_id, count(*) as background
    from (select distinct w.session_id from session_work w where w.ended_at is null) going
    cross join lateral (select * from session_status where session_status.session_id = going.session_id limit 1) st
    where st.status = 'idle' and st.agent_id = any(@agent_ids::uuid[])
      and (not @mine::boolean or (st.owner_issuer = @issuer::text and st.owner_subject = @subject::text))
    group by st.agent_id
), live as (
    select st.agent_id, count(*) as opened,
           count(*) filter (where st.status = 'waiting') as waiting,
           count(*) filter (where st.status = 'waiting' and coalesce(st.owner_subject, '') = @subject::text
               and coalesce(st.owner_issuer, '') = @issuer::text) as needs_response,
           count(*) filter (where st.status = 'running') as running,
           count(*) filter (where st.status = 'queued') as queued,
           count(*) filter (where st.status = 'failed') as failed,
           count(*) filter (where st.status = 'idle') as idle
    from session_status st
    where st.agent_id = any(@agent_ids::uuid[])
      and (not @mine::boolean or (st.owner_issuer = @issuer::text and st.owner_subject = @subject::text))
    group by st.agent_id
), ended as (
    select s.agent_id, count(*) as ended_sessions from sessions s
    where s.agent_id = any(@agent_ids::uuid[]) and s.ended_at >= sqlc.narg(since)::timestamptz
      and s.ended_at < coalesce(sqlc.narg(until)::timestamptz, statement_timestamp())
      and (not @mine::boolean or (s.owner_issuer = @issuer::text and s.owner_subject = @subject::text))
    group by s.agent_id
)
select agent.id::uuid as agent_id, statement_timestamp()::timestamptz as observed_at,
       coalesce((select s.active_at from sessions s where s.agent_id = agent.id
                 and (not @mine::boolean or (s.owner_issuer = @issuer::text and s.owner_subject = @subject::text))
                 order by s.active_at desc, s.id desc limit 1), '0001-01-01 00:00:00+00')::timestamptz as last_active_at,
       coalesce(live.opened, 0)::bigint as opened, coalesce(live.waiting, 0)::bigint as waiting,
       coalesce(live.needs_response, 0)::bigint as needs_response, coalesce(live.running, 0)::bigint as running,
       coalesce(live.queued, 0)::bigint as queued, coalesce(live.failed, 0)::bigint as failed,
       (coalesce(live.idle, 0) - coalesce(working.background, 0))::bigint as idle,
       coalesce(working.background, 0)::bigint as background,
       coalesce(ended.ended_sessions, 0)::bigint as ended_sessions
from unnest(@agent_ids::uuid[]) as agent(id)
left join live on live.agent_id = agent.id
left join working on working.agent_id = agent.id
left join ended on ended.agent_id = agent.id
order by agent.id;

-- name: RequestStats :many
-- What was asked in the period and what it took, follow-ups included: a row
-- for each agent and one, without an agent, for each bucket. The bucket of a
-- request is the number of starts that it did not come before. One read
-- serves both, and adding up each session first keeps them cheap.
select coalesce(part.agent_id, '00000000-0000-0000-0000-000000000000')::uuid as agent_id,
       coalesce(part.bucket, 0)::integer as bucket,
       sum(part.requests)::bigint as requests,
       count(distinct part.session_id) filter (where part.requests > 0) as distinct_sessions,
       sum(part.failed)::bigint as failed_requests, sum(part.waiting)::bigint as waiting_requests,
       sum(part.reported)::bigint as reported, (count(part.tokens) > 0)::boolean as used,
       coalesce(sum(part.tokens), 0)::bigint as tokens, coalesce(sum(part.inputs), 0)::bigint as inputs,
       coalesce(sum(part.outputs), 0)::bigint as outputs, coalesce(sum(part.cached), 0)::bigint as cached
from (
    select s.agent_id, t.session_id, width_bucket(t.created_at, @starts::timestamptz[]) as bucket,
           count(*) as requests, count(*) filter (where t.state = 'failed') as failed,
           count(*) filter (where t.waiting_since is not null and t.ended_at is null
                            and t.cancel_requested_at is null and t.failure_reason is null) as waiting,
           count(t.total_tokens) filter (where t.ended_at is not null) as reported,
           sum(t.total_tokens) filter (where t.ended_at is not null) as tokens,
           sum(t.input_tokens) filter (where t.ended_at is not null) as inputs,
           sum(t.output_tokens) filter (where t.ended_at is not null) as outputs,
           sum(t.cached_read_tokens) filter (where t.ended_at is not null) as cached
    from turns t join sessions s on s.id = t.session_id
    where s.agent_id = any(@agent_ids::uuid[]) and t.created_at >= @since and t.created_at < @until
      -- A request makes its session active, so the others need no look.
      and s.active_at >= @since
      and (not @mine::boolean or (s.owner_issuer = @issuer::text and s.owner_subject = @subject::text))
    group by 1, 2, 3
    union all
    select s.agent_id, w.session_id, width_bucket(w.started_at, @starts::timestamptz[]),
           0, 0, 0, 0, sum(w.total_tokens), sum(w.input_tokens), sum(w.output_tokens), sum(w.cached_read_tokens)
    from session_work w join sessions s on s.id = w.session_id
    where s.agent_id = any(@agent_ids::uuid[]) and w.total_tokens is not null
      and w.started_at >= @since and w.started_at < @until
      and (not @mine::boolean or (s.owner_issuer = @issuer::text and s.owner_subject = @subject::text))
    group by 1, 2, 3
) part
group by grouping sets ((part.agent_id), (part.bucket));

-- name: DeleteSessionFiles :exec
with removed as (
    delete from files using turns where files.turn_id = turns.id and turns.session_id = @session_id
    returning files.id, files.agent_id
)
insert into session_cleanup (session_id, space_id, file_id)
select @session_id::uuid, agents.space_id, removed.id
from removed join agents on agents.id = removed.agent_id;

-- name: DeleteSessionItems :exec
delete from turn_items using turns where turn_items.turn_id = turns.id and turns.session_id = @session_id;

-- name: DeleteSessionMessages :exec
delete from turn_messages using turns where turn_messages.turn_id = turns.id and turns.session_id = @session_id;

-- name: DeleteSessionTurns :exec
delete from turns where session_id = @session_id;

-- name: DetachSessions :exec
-- Lock descendants in a stable order before releasing storage.
with related as (
    select id from sessions
    where parent_id = @source::uuid or root_id = @source::uuid
    order by id for no key update
)
update sessions s set parent_id = nullif(s.parent_id, @source::uuid),
    root_id = nullif(s.root_id, @source::uuid)
from related where s.id = related.id;

-- name: DeleteSession :exec
with removed as (
    delete from sessions where sessions.id = @id returning id, agent_id, sandbox, sandbox_uid
)
insert into session_cleanup (session_id, space_id, sandbox, sandbox_uid)
select removed.id, agents.space_id, removed.sandbox, removed.sandbox_uid
from removed join agents on agents.id = removed.agent_id
where removed.sandbox is not null;

-- name: QueueLateSandbox :exec
-- Only an ended or deleted session can no longer adopt this actor.
insert into session_cleanup (session_id, space_id, sandbox, sandbox_uid)
select @session_id::uuid, spaces.id, @name::text, @uid::text
from spaces
where spaces.atespace is not distinct from nullif(@atespace::text, '')
  and not exists (select from sessions where sessions.id = @session_id and (ended_at is null or sessions.sandbox_uid = @uid));

-- name: ClaimSessionCleanup :many
-- A Supervisor that stops after claiming a batch leaves it due again.
with batch as (
    select id from session_cleanup
    where retry_at <= now() and (sqlc.narg(session_id)::uuid is null or session_id = sqlc.narg(session_id))
    order by retry_at, id limit @max for update skip locked
)
update session_cleanup as c set retry_at = now() + make_interval(secs => @seconds::float8)
from batch where c.id = batch.id
returning c.*;

-- name: FinishSessionCleanup :exec
with done as (
    delete from session_cleanup where id = any(@ids::bigint[]) returning file_id
)
delete from file_storage using done where file_storage.file_id = done.file_id;

-- name: SetSessionActive :one
-- Queue concurrent submissions on a stable session key. Waiting on the
-- row alone can make a writer wait again for each new version of the row.
update sessions set active_at = greatest(active_at, now())
from pg_advisory_xact_lock(hashtextextended('aviary:session:' || (@id::uuid)::text, 0))
where id = @id
returning owner_issuer, owner_subject;

-- name: SessionInactiveBefore :one
-- active_at already includes this turn and may include turns queued after it.
select (sessions.created_at <= @since::timestamptz and not exists (
    select from turns where turns.session_id = sessions.id
      and turns.seq < @seq and turns.created_at > @since::timestamptz
))::boolean as inactive
from sessions where sessions.id = @session_id;

-- name: CreateTurn :one
-- Returns no row if the session does not exist or has ended.
with queued as (
    insert into turns (id, session_id, seq, state, sender_issuer, sender_subject, parent_turn_id, root_turn_id, depth)
    select @id::uuid, sessions.id,
           (select coalesce(max(seq), 0) + 1 from turns where session_id = sessions.id),
           'queued', sessions.owner_issuer, sessions.owner_subject,
           sqlc.narg(parent_turn_id)::uuid, sqlc.narg(root_turn_id)::uuid, @depth
    from sessions where sessions.id = @session_id and sessions.ended_at is null
    returning *
), sent as (
    insert into turn_messages (turn_id, message, submission_key)
    select id, sqlc.narg(message)::jsonb::json, sqlc.narg(submission_key)::bytea
    from queued where sqlc.narg(message)::jsonb is not null
)
select * from queued;

-- name: DelegationDepth :one
-- Returns how deep a turn that the authenticated parent begins would be,
-- or no row if the parent cannot begin one now. Serialize with the end of
-- that parent, not a later turn in its session. For a call back into the
-- same session SetSessionActive already excludes EndTurn, so avoid locking
-- a turn after its status.
with caller as (
    select t.id, t.session_id, t.depth from turns t
    join sessions source on source.id = t.session_id
    join sessions target on target.id = @target_id::uuid
    where t.id = @parent_id::uuid and coalesce(t.root_turn_id, t.id) = @root_id::uuid
      and source.ended_at is null and aviary_caller(source.id) = t.id
      and source.owner_issuer is not distinct from target.owner_issuer
      and source.owner_subject is not distinct from target.owner_subject
), active as (
    select t.id from turns t join caller c on t.id = c.id
    where c.session_id <> @target_id::uuid and t.state = 'running'
      and t.failure_reason is null and t.cancel_requested_at is null
    for share of t
), background as (
    select r.session_id from session_receivers r join caller c on r.session_id = c.session_id
    where r.busy and r.listening and c.session_id <> @target_id::uuid
      and exists (select from session_work w where w.session_id = r.session_id
                  and w.ended_at is null and w.turn_id = c.id)
    for share of r
)
select (caller.depth + 1)::integer as depth from caller
where caller.session_id = @target_id::uuid or exists (select from active) or exists (select from background);

-- name: CountDelegatedTurns :one
-- Counts what has not ended of all that a request led to.
select count(*) from turns where root_turn_id = @root_id::uuid and ended_at is null;

-- name: RootGeneration :one
select count(*) as executions,
       coalesce(sum(recorded_seq + coalesce(g.events, 0)), 0)::bigint as events,
       coalesce(sum(generated_bytes + coalesce(g.bytes, 0)), 0)::bigint as bytes
from turns left join session_generation g on turns.id = g.turn_id
where execution_id is not null
  and ((id = @root::uuid and root_turn_id is null) or root_turn_id = @root);

-- name: SubmittedTurn :one
select turn_id from turn_messages where submission_key = @key::bytea;

-- name: SameMessage :one
select (message::jsonb = @sent::jsonb)::boolean as same from turn_messages where turn_id = @turn_id;

-- name: GetTurn :one
select sqlc.embed(t), now()::timestamptz as observed_at from turns t where t.id = @id;

-- name: GetAgentTurn :one
select t.id, t.session_id, t.seq, t.state, t.ended_at, t.cancel_requested_at, t.failure_reason, sqlc.embed(s)
from turns t join sessions s on s.id = t.session_id
where t.id = @id and s.agent_id = @agent_id;

-- name: NamePerson :exec
-- Keeps the person's name, writing nothing if it is the one kept.
insert into people (issuer, subject, name) values (@issuer, @subject, @name)
on conflict (issuer, subject) do update set name = excluded.name where people.name <> excluded.name;

-- name: GetPersonName :one
select name from people where issuer = @issuer and subject = @subject;

-- name: ClaimTurnWriter :one
-- Only the version observed before renewing the lease can be claimed.
update turns set writer_id = @writer::uuid, record_revision = record_revision + 1
where id = @id and state in ('dispatching', 'running') and ended_at is null
  and writer_id is not distinct from sqlc.narg(previous_writer)::uuid
  and record_revision = @revision
returning record_revision;

-- name: GrantTurn :one
-- Lock the session before the turn. ClearSandbox takes the same lock.
with actor as (
    select s.id from sessions s
    where s.id = @session_id and s.sandbox = @name::text and s.sandbox_uid = @uid::text
      and s.ended_at is null
    for share
), receiver as materialized (
    select r.lost_at from session_receivers r join actor on actor.id = r.session_id
    where r.sandbox_uid = @uid::text
    for share of r
), ready as (
    select t.id, t.dispatched_at from turns t join actor on actor.id = t.session_id
    where t.id = @id and t.writer_id = @writer::uuid and t.record_revision = @revision
      and t.state = 'dispatching' and t.ended_at is null and t.cancel_requested_at is null
      and t.started_at is null and t.recorded_seq = 0
      and not exists (select from receiver where lost_at is not null)
    for no key update of t
)
update turns set state = 'running', execution_id = @execution::uuid, record_revision = record_revision + 1
from ready
where turns.id = ready.id and clock_timestamp() < ready.dispatched_at + make_interval(secs => @seconds::float8)
returning turns.record_revision;

-- name: CanActivate :one
select exists (
    select 1 from turns t join sessions s on s.id = t.session_id
    where t.id = @id and t.writer_id = @writer::uuid and t.record_revision = @revision
      and t.state = 'running' and t.execution_id = @execution::uuid and t.ended_at is null
      and t.cancel_requested_at is null and t.failure_reason is null and t.started_at is null
      and t.recorded_seq = 0 and s.id = @session_id and s.sandbox = @name::text and s.sandbox_uid = @uid::text
      and not exists (select from session_receivers r where r.session_id = s.id and r.sandbox_uid = s.sandbox_uid
                      and r.lost_at is not null)
      and clock_timestamp() < t.dispatched_at + make_interval(secs => @seconds::float8)
);

-- name: BeginTurnReplay :one
-- Finishing appends an event. No event can follow a terminal one.
update turns set replay_through = @through::bigint, replay_finished = @finished::bool,
       control_deadline = coalesce(control_deadline, sqlc.narg(deadline)::timestamptz),
       record_revision = record_revision + 1
where id = @id and writer_id = @writer::uuid and record_revision = @revision
  and state = 'running' and failure_reason is null
  and @through::bigint > 0
  and ((@through::bigint = greatest(recorded_seq, replay_through) and @finished::bool = replay_finished)
    or (@through::bigint > greatest(recorded_seq, replay_through) and not replay_finished))
  and (control_deadline is null or control_deadline > clock_timestamp())
returning record_revision;

-- name: CompleteTurnReplay :one
update turns t set replay_through = 0, record_revision = record_revision + 1,
       control_deadline = case when @runner_stopping::bool or exists (
           select 1 from turn_requests r where r.turn_id = t.id
             and r.answered_at is not null and r.resolved_seq is null
       ) then control_deadline end
where t.id = @id and writer_id = @writer::uuid and record_revision = @revision
  and state = 'running' and failure_reason is null
  and replay_through > 0 and recorded_seq = replay_through
  and (control_deadline is null or control_deadline > clock_timestamp())
returning record_revision, control_deadline;

-- name: SetRecoveryDeadline :one
-- A retry cannot extend an existing deadline or clear an expired one.
update turns set control_deadline = sqlc.narg(deadline)::timestamptz,
       record_revision = record_revision + 1
where id = @id and writer_id = @writer::uuid and record_revision = @revision
  and state = 'running' and failure_reason is null and cancel_requested_at is null
  and ((control_deadline is null and sqlc.narg(deadline)::timestamptz is not null)
    or (replay_through = 0 and control_deadline > clock_timestamp() and sqlc.narg(deadline)::timestamptz is null))
returning record_revision;

-- name: QuarantineTurn :execrows
update turns set control_deadline = least(control_deadline, stamp.at),
       status_changed_at = greatest(status_changed_at, date_trunc('milliseconds', least(control_deadline, stamp.at))),
       record_revision = record_revision + 1
from (select clock_timestamp() as at) stamp
where id = @id and writer_id = @writer::uuid and record_revision = @revision and state = 'running'
  and failure_reason is not null and control_deadline > clock_timestamp();

-- name: FirstUnfinished :one
-- Returns the number of the session's first turn that has not ended, or of the
-- one after its last.
select coalesce((select min(t.seq) from turns t where t.session_id = @session_id and t.ended_at is null),
                (select max(l.seq) + 1 from turns l where l.session_id = @session_id), 1)::integer as seq;

-- name: SessionStopping :one
select exists (select 1 from turns where session_id = @session_id and state = 'running'
               and ended_at is null and failure_reason is not null);

-- name: LimitTurn :one
-- Asks a turn to stop at a limit. One that a person cancelled first stays
-- cancelled.
update turns set cancel_requested_at = now(), limit_reason = @reason::text, limit_message = @message::text,
       status_changed_at = greatest(status_changed_at, date_trunc('milliseconds', statement_timestamp())),
       record_revision = record_revision + 1
where id = @id and writer_id = @writer::uuid and record_revision = @revision
  and state = 'running' and ended_at is null and cancel_requested_at is null and failure_reason is null
returning record_revision, cancel_requested_at;

-- name: RequestStop :one
update turns set failure_reason = @reason::text, failure_message = @message::text, failure_data = sqlc.narg(data)::jsonb::json,
       status_changed_at = greatest(status_changed_at, date_trunc('milliseconds', statement_timestamp())),
       control_deadline = @deadline::timestamptz, stop_control_seq = @control_seq::bigint,
       record_revision = record_revision + 1
where id = @id and writer_id = @writer::uuid and record_revision = @revision
  and state = 'running' and ended_at is null and failure_reason is null
returning record_revision;

-- name: SaveTurnCheckpoint :one
-- The items can only be written through the row that advanced the cursor.
with advanced as (
    update turns set recorded_seq = @through::bigint, generated_bytes = @generated_bytes::bigint,
           last_output_seq = @last_output::bigint,
           record_digest = sqlc.narg(digest)::bytea,
           replay_through = case when @through::bigint >= replay_through then 0 else replay_through end,
           control_deadline = case
               -- A question can pause MaxTurn while the Runner still owes a confirmation.
               when sqlc.narg(recovery_deadline)::timestamptz is not null and cancel_requested_at is null
                    and failure_reason is null and (@runner_stopping::bool or replay_through > @through::bigint or exists (
                        select 1 from turn_requests r where r.turn_id = turns.id
                          and r.answered_at is not null and r.resolved_seq is null
                    )) then coalesce(control_deadline, sqlc.narg(recovery_deadline)::timestamptz)
               -- The request transition follows this update in the same transaction.
               when not @runner_stopping::bool
                    and (replay_through = @through::bigint or (replay_through = 0 and @resolving::text <> ''))
                    and failure_reason is null and control_deadline > clock_timestamp() and not exists (
                   select 1 from turn_requests r where r.turn_id = turns.id
                     and r.answered_at is not null and r.resolved_seq is null
                     and r.request_id <> @resolving::text
               ) then null
               else control_deadline
           end,
           record_revision = record_revision + 1
    where id = @id and state = 'running' and ended_at is null
      and writer_id = @writer::uuid and record_revision = @revision
      and recorded_seq = @previous_seq::bigint and recorded_seq < @through::bigint
      and (not replay_finished or @through::bigint < replay_through)
      and (replay_through = 0 or (failure_reason is null and
           (control_deadline is null or control_deadline > clock_timestamp())))
      and (last_output_seq = @last_output::bigint or recorded_seq < @last_output::bigint)
    returning id, record_revision
)
select record_revision from advanced where aviary_save_items(id,
    @seqs::integer[], @items::json[], @message_ids::text[], @fields::jsonb[], @patches::integer[],
    @names::text[], @offsets::bigint[], @bodies::bytea[], @digests::bytea[]);

-- name: UpsertTurnItems :exec
select aviary_save_items(@turn_id::uuid,
    @seqs::integer[], @items::json[], @message_ids::text[], @fields::jsonb[], @patches::integer[],
    @names::text[], @offsets::bigint[], @bodies::bytea[], @digests::bytea[]);

-- name: ListCheckpointRequests :many
select * from turn_requests where turn_id = @turn_id order by request_seq;

-- name: ListHistoryRequests :many
select * from turn_requests
where turn_id = any(@ids::uuid[])
order by turn_id, request_seq;

-- name: WaitingRequestIDs :many
select r.turn_id, r.request_id from turn_requests r join turns t on t.id = r.turn_id
where r.turn_id = any(@ids::uuid[]) and r.resolved_seq is null and r.answered_at is null
  and t.state = 'running' and t.ended_at is null and t.cancel_requested_at is null and t.failure_reason is null
order by r.turn_id, r.request_seq;

-- name: GetTurnInput :one
select sqlc.embed(t), greatest(0, extract(epoch from s.sandbox_sleep_lease_until - now()))::float8 as sleep_remaining
from turns t join sessions s on s.id = t.session_id
where t.id = @id;

-- name: ListOpenTurnRequests :many
select r.* from turn_requests r join turns t on t.id = r.turn_id
where r.turn_id = @turn_id and r.resolved_seq is null
  and t.state = 'running' and t.ended_at is null and t.cancel_requested_at is null and t.failure_reason is null
order by r.request_seq;

-- name: FirstWaitingRequest :one
select r.request_id, r.item_seq, r.request, coalesce(r.surface_id, '')::text as surface, t.status_changed_at
from turn_requests r join turns t on t.id = r.turn_id
where r.turn_id = @turn_id and r.resolved_seq is null and r.answered_at is null
  and t.state = 'running' and t.ended_at is null and t.cancel_requested_at is null and t.failure_reason is null
order by r.request_seq limit 1;

-- name: CreateTurnRequest :execrows
insert into turn_requests (turn_id, request_id, request_seq, item_seq, surface_id, request, tool_kind, title, description)
values (@turn_id, @request_id, @request_seq, @item_seq, nullif(@surface_id::text, ''), sqlc.narg(request)::json,
        nullif(left(@tool_kind::text, 200), ''), nullif(left(@title::text, 200), ''), nullif(left(@description::text, 200), ''))
on conflict (turn_id, request_id) do nothing;

-- name: ResolveTurnRequest :execrows
-- Once confirmed the public items carry the answer. Keep the message ID
-- and fingerprint to recognize retries for the rest of the turn.
update turn_requests set resolved_seq = @resolved_seq::bigint, cancelled = @cancelled,
       request = null, option_id = null, reply = null,
       message = case when @cancelled::boolean and surface_id is not null then message end,
       answered_by = case when @cancelled::boolean and surface_id is not null then answered_by end
where turn_id = @turn_id and request_id = @request_id and item_seq = @item_seq
  and surface_id is not distinct from nullif(@surface_id::text, '') and resolved_seq is null
  and (@cancelled::boolean or answered_at is not null);

-- name: LockTurnForAnswer :one
-- Serialize acceptance with checkpoints before reading the latest requests.
select t.record_revision, s.owner_issuer, s.owner_subject
from turns t join sessions s on s.id = t.session_id
where t.id = @id and t.state = 'running' and t.ended_at is null and t.cancel_requested_at is null and t.failure_reason is null
for update of t;

-- name: GetTurnAnswer :one
select request_id, answer_hash from turn_requests
where turn_id = @turn_id and answer_message_id = @message_id::text;

-- name: AcceptTurnAnswer :one
with accepted as (
    update turn_requests r set answered_at = statement_timestamp(),
           answer_message_id = @message_id::text, answer_hash = @answer_hash::bytea,
           message = @message::json, answered_by = sqlc.narg(answered_by)::json,
           option_id = nullif(@option_id::text, ''), reply = sqlc.narg(reply)::json
    where r.turn_id = @turn_id and r.request_id = @request_id
      and r.answered_at is null and r.resolved_seq is null
      and (r.surface_id is null) = (@option_id::text <> '')
      and not exists (select 1 from turn_requests prior
                      where prior.turn_id = r.turn_id and prior.answer_message_id = @message_id)
    returning r.turn_id, r.item_seq, r.request_seq, r.request
), revised as (
    update turns set record_revision = record_revision + 1
    from accepted where turns.id = accepted.turn_id
)
select item_seq, request_seq, request from accepted;

-- name: UpdateRequestWait :one
-- Overlapping requests share one wait. Replacing the oldest unanswered
-- question changes the visible status without restarting the wait clock.
with pending as (
    select waiting_since as since,
           (select request_seq from turn_requests where turn_id = @turn_id
            and resolved_seq is null and answered_at is null order by request_seq limit 1) as first_seq,
           -- Runner confirmation of an accepted answer cannot replace a question.
           (select r.request_seq from turn_requests r where r.turn_id = @turn_id and r.request_id = @request_id::text
            and (resolved_seq is null or answered_at is null)) as changed_seq
    from turns where id = @turn_id
)
update turns set waiting_since = case when first_seq is not null then coalesce(since, statement_timestamp()) end,
       waited = waited + case when first_seq is null then extract(epoch from statement_timestamp() - since) else 0 end,
       status_changed_at = case when cancel_requested_at is null and failure_reason is null
                                then greatest(status_changed_at, date_trunc('milliseconds', statement_timestamp()))
                                else status_changed_at end
from pending
where turns.id = @turn_id and (
    (first_seq is null and since is not null) or
    (first_seq is not null and (since is null or changed_seq < first_seq)
     and cancel_requested_at is null and failure_reason is null)
)
returning (case when first_seq is null then extract(epoch from statement_timestamp() - since) else 0 end)::float8 as duration;

-- name: GetTurnPosition :one
select t.session_id, t.seq from turns t join sessions s on s.id = t.session_id
where t.id = @id and s.agent_id = @agent_id;

-- name: PublishQuarantines :exec
-- A concurrent finish may already have chosen a time before the deadline.
-- Leave locked turns at their last committed status until the next read.
with due as (
    select id from turns
    where id = any(@ids::uuid[]) and stop_control_seq is not null and control_deadline <= now()
        and status_changed_at < date_trunc('milliseconds', control_deadline)
    for no key update skip locked
)
update turns t set status_changed_at = date_trunc('milliseconds', t.control_deadline)
from due where t.id = due.id;

-- name: TaskWindow :one
-- A deadline can move a task onto the page even if its stored time
-- misses the filter. Check pending stops across the whole scope.
with scope as (
    select s.id from sessions s where s.agent_id = @agent_id::uuid and @all_contexts::boolean
    union all
    select s.id from sessions s where s.agent_id = @agent_id::uuid and not @all_contexts::boolean and s.id = @session_id::uuid
), tasks as not materialized (
    select t.id, t.session_id, t.seq, t.state, t.ended_at, t.status_changed_at,
           case when sqlc.narg(states)::text[] is null then true
                when t.state = 'running' and t.waiting_since is not null
                     and t.cancel_requested_at is null and t.failure_reason is null
                then 'waiting' = any(sqlc.narg(states)::text[])
                else t.state = any(sqlc.narg(states)::text[]) end as matches,
           (t.status_changed_at, t.session_id, t.seq) <
               (coalesce(sqlc.narg(before_at)::timestamptz, 'infinity'::timestamptz),
                @before_session::uuid, @before_seq::int) as remaining
    from turns t
    where t.status_changed_at >= coalesce(sqlc.narg(since)::timestamptz, '-infinity'::timestamptz)
), candidates as (
    -- A session contributes at most one page and the next key.
    select k.id, s.id as session_id, k.status_changed_at, k.seq
    from scope s cross join lateral (
        select t.id, t.status_changed_at, t.seq from tasks t
        -- A known session can be much longer than the planner's average
        -- for a session drawn from scope.
        where t.session_id = case when @all_contexts::boolean then s.id else @session_id::uuid end
          and matches and remaining
        order by status_changed_at desc, seq desc limit (1 + @count::int)
    ) k
), exceptions as not materialized (
    select * from tasks t where t.session_id = @session_id::uuid and t.ended_at is null
    union all
    select * from tasks t where t.session_id = @session_id::uuid and t.ended_at is not null and t.state <> 'completed'
)
-- Session sequences are contiguous. Use the partial indexes to count
-- exceptions and to find less common states without scanning successes.
select case when @all_contexts::boolean or @includes_completed::boolean then array(
           select id from candidates
           order by status_changed_at desc, session_id desc, seq desc limit (1 + @count::int)
       ) else array(
           select id from exceptions where matches and remaining
           order by status_changed_at desc, seq desc limit (1 + @count::int)
       ) end::uuid[] as ids,
       case when @all_contexts::boolean and sqlc.narg(states)::text[] is null and sqlc.narg(since)::timestamptz is null then
           (select coalesce(sum((select max(t.seq) from turns t where t.session_id = s.id)), 0) from scope s)
       when not @all_contexts::boolean and @includes_completed::boolean and sqlc.narg(since)::timestamptz is null then
           (select coalesce(max(t.seq), 0) from turns t where t.session_id = @session_id::uuid)
           - (select count(*) from exceptions where sqlc.narg(states)::text[] is not null and not matches)
       when not @all_contexts::boolean and not @includes_completed::boolean then
           (select count(*) from exceptions where matches)
       else
           (select count(*) from tasks t join scope s on s.id = t.session_id where matches)
       end::bigint as total,
       array(select t.id from turns t join scope s on s.id = t.session_id
             where t.ended_at is null and t.state = 'running' and t.stop_control_seq is not null
               and t.control_deadline <= now() and t.status_changed_at < date_trunc('milliseconds', t.control_deadline))::uuid[] as due
where @all_contexts::boolean or exists (select 1 from scope);

-- name: HasUnfinishedTurn :one
select exists (select 1 from turns where session_id = @session_id and ended_at is null);

-- name: ListTurns :many
select * from turns
where session_id = @session_id and seq < @before
order by seq desc limit @count;

-- name: ListTurnCards :many
-- Session lists need only the latest state, the waiting turn ID, what that
-- turn asks first and since when the session waits.
-- History uses the same projection, with the input and display names.
select t.id, t.session_id, t.seq, t.state, t.created_at, t.status_changed_at, t.dispatched_at,
       t.started_at, t.cancel_requested_at, t.ended_at, t.waiting_since, t.stop_reason, t.failure_reason,
       coalesce(case when octet_length(t.failure_message) > 4096 then left(t.failure_message, 512)
                     else t.failure_message end, '')::text as failure_message,
       coalesce(octet_length(t.failure_message),0)::int as failure_bytes,
       case when @history::boolean and not @omit_data::boolean and octet_length(t.failure_data::text) <= 4096 then t.failure_data end::json as failure_data,
       case when @omit_data then 0 else coalesce(octet_length(t.failure_data::text),0) end::int as data_bytes,
       t.total_tokens, t.input_tokens, t.output_tokens, t.thought_tokens, t.cached_read_tokens, t.cached_write_tokens,
       t.sender_issuer, t.sender_subject, t.cancelled_by_issuer, t.cancelled_by_subject, t.record_incomplete,
       t.forgotten_at, t.forgotten_after, t.control_deadline, t.execution_id, t.outcome_unknown,
       t.record_revision, t.last_output_seq, t.recorded_seq, t.generated_bytes, t.parent_turn_id, t.root_turn_id,
       waiting.id as waiting_turn_id, st.waiting_since as session_waits_since, now()::timestamptz as observed_at,
       (asked.request_seq is not null)::boolean as asks, (asked.surface_id is not null)::boolean as asks_surface,
       coalesce(asked.tool_kind, '')::text as asks_tool_kind, coalesce(asked.title, '')::text as asks_title,
       coalesce(asked.description, '')::text as asks_description,
       case when @history and (t.ended_at is not null or sqlc.arg(tasks)::boolean) then coalesce((
           select i.seq from turn_items i where i.turn_id=t.id and i.item::text = '{"type":"message"}'
           order by i.seq desc limit 1
       ), 0) else 0 end::int as last_message_item,
       -- Distinguish one omitted surface from a collection without a count.
       array(select i.seq from turn_items i where sqlc.arg(tasks)::boolean
             and i.turn_id=t.id and i.item::text like '{"id":%,"type":"surface"}'
             order by i.seq desc limit 2)::int[] as result_surfaces,
       case when octet_length(m.message::text) <= 8192 then m.message end::json as message,
       coalesce(octet_length(m.message::text),0)::int as message_bytes, coalesce(m.preview,'')::text as preview,
       coalesce(m.preview_files, false)::boolean as preview_files,
       coalesce(m.surface_task,'')::text as surface_task,
       case when sqlc.arg(tasks) then coalesce(m.preview_message_id,'') else '' end::text as preview_message_id,
       -- Rebuilding a live record needs every request, including resolved
       -- ones. Leave a large set on the snapshot path.
       case when sqlc.arg(request_bytes)::int > 0 and t.ended_at is null and t.state <> 'queued' then (
           select count(*) > sqlc.arg(request_limit)::int or coalesce(sum(r.bytes),0) > sqlc.arg(request_bytes)
           from (select aviary_receipt_size(q) as bytes from turn_requests q
                 where q.turn_id=t.id limit (sqlc.arg(request_limit)::int + 1)) r
       ) else false end::boolean as partial_requests,
       coalesce(sender.name,'')::text as sender_name, coalesce(canceller.name,'')::text as canceller_name,
       parent.session_id as parent_session_id
from (
    select page.* from unnest(@session_ids::uuid[]) as listed(session_id)
    cross join lateral (select * from turns where turns.session_id = listed.session_id
                        and turns.seq < @before::bigint order by turns.seq desc limit @count::int) as page
    union all
    select * from turns where turns.id = any(@task_ids::uuid[])
) t
left join turns waiting on not @history and @task_ids::uuid[] is null and waiting.session_id = t.session_id and waiting.ended_at is null
    and waiting.state <> 'queued' and waiting.waiting_since is not null
    and waiting.cancel_requested_at is null and waiting.failure_reason is null
left join lateral (select r.request_seq, r.surface_id, r.tool_kind, r.title, r.description from turn_requests r
                   where r.turn_id = waiting.id and r.resolved_seq is null and r.answered_at is null
                   order by r.request_seq limit 1) asked on true
left join session_status st on not @history and @task_ids::uuid[] is null and st.session_id = t.session_id
left join turn_messages m on @history and not @omit_input::boolean and m.turn_id = t.id
left join turns parent on @history and parent.id = t.parent_turn_id
left join people sender on @history and sender.issuer = t.sender_issuer and sender.subject = t.sender_subject
left join people canceller on @history and t.state = 'cancelled'
    and canceller.issuer = t.cancelled_by_issuer and canceller.subject = t.cancelled_by_subject
order by array_position(@task_ids::uuid[], t.id), t.seq desc;

-- name: ListCalls :many
-- Lists the turns that the agent of the session began with agents of the
-- spaces, with IDs below @before, newest first. A call has the root of its
-- caller, by which calls are indexed.
select calls.id as turn_id, sqlc.embed(sessions)
from turns callers
join turns calls on calls.root_turn_id = coalesce(callers.root_turn_id, callers.id)
    and calls.parent_turn_id = callers.id
join sessions on sessions.id = calls.session_id
join agents on agents.id = sessions.agent_id
where callers.session_id = @session_id and calls.id < @before::uuid
    and agents.deleted_at is null and agents.space_id = any(@space_ids::uuid[])
order by calls.id desc limit @count;

-- name: CardRequests :many
-- Return the first pending question even if its item falls outside this page.
select turn_id, request_id, surface_id, item_seq
from (
    select r.turn_id, r.request_id, r.surface_id, r.item_seq,
           row_number() over (partition by r.turn_id order by r.request_seq) as position
    from turn_requests r
    where r.turn_id = any(@turn_ids::uuid[]) and r.resolved_seq is null and r.answered_at is null
) as open
where position = 1 or item_seq between @first_item::int and (@last_items::int[])[array_position(@turn_ids::uuid[], turn_id)]
order by turn_id, position;

-- name: GetTurnHarness :one
select agents.harness
from turns
join sessions on sessions.id = turns.session_id
join agents on agents.id = sessions.agent_id
where turns.id = @id;

-- name: CountQueuedTurns :one
select count(*) as total,
       count(*) filter (where sender_issuer = @issuer::text and sender_subject = @subject::text) as by_sender
from turns where state = 'queued';

-- name: LockWorkerPlaces :exec
select pg_advisory_xact_lock(hashtextextended('aviary:worker:' || current_schema() || ':' ||
    @issuer::text || ':' || @subject::text, 0));

-- name: HasWorkerRoom :one
-- Several uses of one sandbox take one place.
select (count(distinct session_id) < @places::int or count(*) filter (where session_id = @session_id::uuid) > 0)::boolean
from used_worker_places where issuer = @issuer::text and subject = @subject::text;

-- name: StuckWorkerPlaces :one
-- Counts the places, a person's and all, that nothing frees by itself:
-- those of background work and of a person in a workspace, beside which
-- the session's next turn can run, and those of turns that hold up what
-- comes after them: the waiter's, one whose stop is unconfirmed, and one
-- that can be waiting for a turn it began. Also tells whether the target
-- has a place in which nothing holds up its next turn.
with uses as (
    select p.session_id, p.issuer, p.subject, p.held_by, p.session_id = @waiter::uuid or exists (
        select from turns t where t.id = p.turn_id and (t.failure_reason is not null and t.control_deadline <= now()
            or exists (select from turns begun where begun.root_turn_id = coalesce(t.root_turn_id, t.id)
                       and begun.ended_at is null and begun.parent_turn_id = t.id))) as holds_up
    from used_worker_places p
)
select count(distinct session_id) filter (where (held_by <> 'turn' or holds_up)
           and issuer = @issuer::text and subject = @subject::text) as by_sender,
       count(distinct session_id) filter (where held_by <> 'turn' or holds_up) as total,
       coalesce(bool_and(not holds_up) filter (where session_id = @target::uuid), false)::boolean as target_goes_on
from uses;

-- name: PlaceHolders :many
-- Lists the sessions whose work holds the person's places, and by what.
select sessions.id, sessions.agent_id, spaces.name as space, sessions.title, array_agg(distinct p.held_by)::text[] as held_by
from used_worker_places p
join sessions on sessions.id = p.session_id
join agents on agents.id = sessions.agent_id
join spaces on spaces.id = agents.space_id
where p.issuer = @issuer::text and p.subject = @subject::text
group by sessions.id, spaces.name
order by sessions.id;

-- name: IsWorking :one
-- Tells whether a turn of the person has not ended, or background work of
-- theirs goes on.
select (exists (select from turns where ended_at is null and sender_issuer = @issuer::text and sender_subject = @subject::text)
     or exists (select from held_worker_places where held_by = 'background' and issuer = @issuer::text and subject = @subject::text))::boolean;

-- name: HasTurnAhead :one
select exists (select from turns where session_id = @session_id and ended_at is null and seq < @seq);

-- name: ReserveWorkerPlace :execrows
-- Check the head again after locking the session. The remote operation
-- happens only after commit. A late release cannot remove a replacement.
insert into worker_places (token, issuer, subject, session_id, turn_id, expires_at)
select @token, @issuer, @subject, @session_id, sqlc.narg(turn_id)::uuid,
       clock_timestamp() + make_interval(secs => @seconds::float8)
where sqlc.narg(turn_id)::uuid is null or exists (
    select 1 from turns t join sessions s on s.id = t.session_id
    where t.id = sqlc.narg(turn_id)::uuid and t.session_id = @session_id
      and t.sender_issuer = @issuer and t.sender_subject = @subject
      and t.state = 'queued' and s.ended_at is null
      and coalesce(s.sandbox_uid, '') = @uid::text
      and coalesce(s.sandbox_state, '') = @sandbox_state::text
      and (s.sandbox_sleep_lease_until is null or s.sandbox_sleep_lease_until <= clock_timestamp())
      and not exists (select 1 from turns ahead
                      where ahead.session_id = t.session_id and ahead.ended_at is null and ahead.seq < t.seq)
)
on conflict (turn_id) do update set token = excluded.token, expires_at = excluded.expires_at
where worker_places.expires_at <= clock_timestamp();

-- name: ReserveWorkspace :execrows
-- One handle, one lease. The caller has locked the session against sleep.
insert into worker_places (token, issuer, subject, session_id, workspace_uid, expires_at)
select @token, @issuer, @subject, s.id, s.sandbox_uid,
       clock_timestamp() + make_interval(secs => @seconds::float8)
from sessions s
where s.id = @session_id and s.sandbox_uid = @uid::text and s.ended_at is null and s.sandbox_state <> 'lost'
  and (s.sandbox_sleep_lease_until is null or s.sandbox_sleep_lease_until <= clock_timestamp());

-- name: RenewWorkerPlace :execrows
-- Take the session lock before renewing a workspace so sleep cannot read
-- an expired lease while its renewal is committing.
with live as materialized (
    select p.token from worker_places p join sessions s on s.id = p.session_id and s.sandbox_uid = p.workspace_uid
    where p.token = @token and s.ended_at is null and s.sandbox_state <> 'lost'
      and (s.sandbox_sleep_lease_until is null or s.sandbox_sleep_lease_until <= clock_timestamp())
    for update of s
)
update worker_places set expires_at = clock_timestamp() + make_interval(secs => @seconds::float8)
where worker_places.token = @token and (workspace_uid is null or exists (select 1 from live))
  and expires_at > clock_timestamp();

-- name: ReleaseWorkerPlace :exec
-- No token means collect expired leases. Keep only the last end of use
-- for the idle clock. Neither a stale handle nor a late cleanup can
-- extend the protection of a different sandbox.
with released as (
    delete from worker_places p
    where (p.token = sqlc.narg(token)::uuid or (sqlc.narg(token)::uuid is null and p.expires_at <= now()))
      -- Closing a workspace also touches its session. Lock it first as
      -- deletion does. A sweep can leave busy sessions for the next pass.
      and case
          when sqlc.narg(token)::uuid is null then
              exists (select 1 from sessions s where s.id = p.session_id for update skip locked)
          when p.workspace_uid is null then true
          else exists (select 1 from sessions s where s.id = p.session_id for update)
      end
    returning p.session_id, p.workspace_uid, p.expires_at
), ends as (
    select session_id, workspace_uid, least(max(expires_at), clock_timestamp()) as used_until
    from released where workspace_uid is not null group by session_id, workspace_uid
)
update sessions set sandbox_used_until = greatest(sessions.sandbox_used_until, ends.used_until)
from ends where sessions.id = ends.session_id and sessions.sandbox_uid = ends.workspace_uid;

-- name: NextTurns :many
-- Take one head per sender before second heads, separately in each group.
-- A successful dispatch moves even an old backlog behind waiting peers
-- on the next read, including a read by another Supervisor. Leave out the
-- senders whose sessions hold all places that one may have, or trying each
-- of them delays everyone else. A turn that waits for a person in one of
-- these places can give it up to another, so try its sender.
with used as materialized (
    select session_id, issuer, subject from used_worker_places where @places::int > 0 and subject <> ''
), full_senders as (
    select issuer, subject from used
    group by issuer, subject having count(distinct session_id) >= @places::int and not bool_or(
        session_id in (select session_id from turns where ended_at is null and waiting_since is not null))
), eligible as (
    select turns.id as turn_id, turns.session_id, agents.harness, coalesce(sessions.sandbox, '') as sandbox,
           coalesce(sessions.sandbox_uid, '') as sandbox_uid, coalesce(sessions.sandbox_state, '') as sandbox_state,
           coalesce(spaces.atespace, '')::text as atespace, next.since::timestamptz as queued_since,
           turns.sender_issuer, turns.sender_subject, coalesce(sessions.sandbox_state = 'awake', false) as awake,
           -- Dispatch skips a sender after a refusal. Try its reusable places first.
           row_number() over (
               partition by coalesce(sessions.sandbox_state = 'awake', false), turns.sender_issuer, turns.sender_subject
               order by case when sessions.sandbox_state = 'awake' and turns.sender_subject is not null then
                   exists (select from held_worker_places p where p.session_id = turns.session_id
                           and p.issuer = turns.sender_issuer and p.subject = turns.sender_subject)
               else false end desc, next.since, turns.id
           ) as round
    from turns
    cross join lateral (select greatest(turns.created_at, max(earlier.ended_at)) as since from turns earlier
                        where earlier.session_id = turns.session_id and earlier.seq < turns.seq) as next
    join sessions on sessions.id = turns.session_id
    join agents on agents.id = sessions.agent_id
    join spaces on spaces.id = agents.space_id
    where turns.state = 'queued'
      and (sessions.sandbox_sleep_lease_until is null or sessions.sandbox_sleep_lease_until <= now())
      and not exists (select 1 from worker_places p where p.turn_id = turns.id and p.expires_at > now())
      and not exists (select 1 from turns ahead
                      where ahead.session_id = turns.session_id and ahead.ended_at is null and ahead.seq < turns.seq)
      and (not exists (select from full_senders f where f.issuer = turns.sender_issuer and f.subject = turns.sender_subject)
           or turns.session_id in (select session_id from used))
), ranked as (
    select eligible.*, row_number() over (partition by awake order by round,
        greatest(queued_since, recent.dispatched_at), queued_since, turn_id) as position
    from eligible
    left join lateral (
        select t.dispatched_at from turns t
        where t.dispatched_awake is not null and t.sender_issuer = eligible.sender_issuer and t.sender_subject = eligible.sender_subject
          and t.dispatched_awake = eligible.awake
        order by t.dispatched_at desc limit 1
    ) recent on true
)
select turn_id, session_id, harness, sandbox, sandbox_uid, sandbox_state, atespace, queued_since,
       coalesce(sender_issuer, '')::text as issuer, coalesce(sender_subject, '')::text as subject
from ranked where position <= @max::int
order by position, queued_since, turn_id;

-- name: IdleSandboxes :many
-- Lists the sessions whose sandboxes are recorded awake and idle, as
-- Store.IdleSandboxes describes, the longest idle first; idle is in seconds.
-- A session's oldest unfinished turn is the one that runs, if any does.
select sessions.id, coalesce(sessions.sandbox, '') as sandbox, coalesce(sessions.sandbox_uid, '') as sandbox_uid,
       extract(epoch from now() - greatest(coalesce(oldest.waiting_since, last.ended_at, sessions.created_at),
                                           sessions.sandbox_used_until, workspace.until, work.ended_at))::float8 as idle
from sessions
left join lateral (select max(p.expires_at) as until from worker_places p
                   where p.session_id = sessions.id and p.workspace_uid = sessions.sandbox_uid) as workspace on true
left join lateral (select max(w.ended_at) as ended_at from session_work w where w.session_id = sessions.id) as work on true
left join lateral (select turns.id, turns.state, turns.sender_issuer, turns.sender_subject, turns.waiting_since, turns.cancel_requested_at, turns.failure_reason,
                          turns.control_deadline, turns.replay_through from turns
                   where turns.session_id = sessions.id and turns.ended_at is null
                   order by turns.seq limit 1) as oldest on true
left join lateral (select turns.ended_at from turns
                   where turns.session_id = sessions.id order by turns.seq desc limit 1) as last on true
where sessions.sandbox is not null and sessions.sandbox_state = 'awake'
  and not exists (select from session_receivers r where r.session_id = sessions.id
                  and (r.busy or greatest(r.tail_until, r.model_until) > now() or r.recover_by is not null or r.listening and r.through < r.required_through))
  and (@subject::text = '' or (oldest.sender_issuer = @issuer::text and oldest.sender_subject = @subject::text
                             and oldest.waiting_since is not null))
  and (oldest.id is null or (@pressure::boolean and oldest.state = 'queued' and oldest.sender_subject is not null
       and not exists (select 1 from worker_places p where p.turn_id = oldest.id and p.expires_at > now()))
       or (oldest.waiting_since is not null and oldest.cancel_requested_at is null and oldest.failure_reason is null
       and oldest.control_deadline is null and oldest.replay_through = 0
       and not exists (select 1 from turn_requests r where r.turn_id = oldest.id
                       and r.answered_at is not null and r.resolved_seq is null)))
  and sessions.ended_at is null
  and (workspace.until is null or workspace.until <= now())
  and (sessions.sandbox_sleep_lease_until is null or sessions.sandbox_sleep_lease_until <= now())
order by idle desc, sessions.id
limit @max;

-- name: BeginSandboxSleep :one
-- Compete with workspace use on the same row, without holding a database
-- connection across the suspend RPC.
update sessions set sandbox_sleep_lease_until = clock_timestamp() + make_interval(secs => @seconds::float8)
where sessions.id = @id and sandbox_uid = @uid::text and sessions.ended_at is null and sandbox_state = 'awake'
  and not exists (select from session_receivers r where r.session_id = sessions.id
                  and (r.busy or greatest(r.tail_until, r.model_until) > now() or r.recover_by is not null or r.listening and r.through < r.required_through))
  and not exists (select 1 from worker_places p where p.session_id = sessions.id
                  and p.workspace_uid = sessions.sandbox_uid and p.expires_at > clock_timestamp())
  and (sandbox_sleep_lease_until is null or sandbox_sleep_lease_until <= clock_timestamp())
  and coalesce((select (@pressure::boolean and state = 'queued' and sender_subject is not null
                       and not exists (select 1 from worker_places p where p.turn_id = turns.id and p.expires_at > now()))
                       or waiting_since is not null and cancel_requested_at is null
                       and failure_reason is null and control_deadline is null and replay_through = 0
                       and not exists (select 1 from turn_requests r where r.turn_id = turns.id
                                       and r.answered_at is not null and r.resolved_seq is null)
                       -- Lock only the revision whose answers we checked. If an answer
                       -- is committing or already advanced it, skip this sleep attempt.
                       and exists (select 1 from turns t where t.id = turns.id and t.record_revision = turns.record_revision
                                   for no key update skip locked)
                from turns where session_id = sessions.id and ended_at is null order by seq limit 1), true)
returning sandbox_sleep_lease_until;

-- name: EndSandboxSleep :one
-- An answer can commit after this snapshot and still see the reservation.
-- Let the running turn check its input after release.
with released as (
    update sessions set sandbox_sleep_lease_until = null
    where sessions.id = @id and sandbox_uid = @uid::text and sandbox_sleep_lease_until = @until::timestamptz
    returning id
)
select t.id, t.state
from released join turns t on t.session_id = released.id
where t.ended_at is null order by t.seq limit 1;

-- name: DispatchTurn :one
-- Dispatches the turn if it is still queued: it may have been cancelled since
-- it was read.
with reserved as (
    delete from worker_places where token = sqlc.narg(token)::uuid and turn_id = @id
      and expires_at > clock_timestamp() returning turn_id
)
update turns set state = 'dispatching', dispatched_at = d.at, dispatched_awake = @awake::boolean,
       status_changed_at = greatest(status_changed_at, date_trunc('milliseconds', d.at))
from (select clock_timestamp() as at) d
where id = @id and state = 'queued'
  and ((sqlc.narg(token)::uuid is null and sender_subject is null) or exists (select 1 from reserved))
returning dispatched_at::timestamptz as dispatched;

-- name: DispatchedTurns :many
-- A quarantined turn is asked about less often than others, except in a
-- session that has ended: that one's sandbox is being deleted.
select turns.id, coalesce(extract(epoch from now() - cancel_requested_at), 0)::float8 as cancelling,
       exists (
           select 1 from turn_requests r where r.turn_id = turns.id
             and r.answered_at is not null and r.resolved_seq is null
       ) as check_input,
       (failure_reason is not null and control_deadline <= now() and sessions.ended_at is null)::boolean as rarely
from turns join sessions on sessions.id = turns.session_id
where turns.ended_at is null and turns.state in ('dispatching', 'running');

-- name: ListUnfinishedTurns :many
-- Lists the turns that have not ended. age is the seconds since the turn left
-- the queue or, for a queued turn, since its message.
select agents.harness, turns.state, (turns.started_at is not null)::boolean as started,
       (turns.waiting_since is not null and turns.cancel_requested_at is null and turns.failure_reason is null)::boolean as waiting,
       (turns.failure_reason is not null and turns.control_deadline <= now())::boolean as quarantined,
       extract(epoch from now() - coalesce(turns.dispatched_at, turns.created_at))::float8 as age
from turns
join sessions on sessions.id = turns.session_id
join agents on agents.id = sessions.agent_id
where turns.ended_at is null;

-- name: FollowedTurn :one
select sqlc.embed(turns), agents.id as agent_id, agents.harness, agents.instructions, agents.model,
       coalesce((select max(seq) from turn_items where turn_id = turns.id), 0)::integer as item_count,
       sessions.sandbox, sessions.sandbox_uid, sessions.sandbox_state, coalesce(spaces.atespace, '')::text as atespace,
       extract(epoch from now() - coalesce(turns.dispatched_at, turns.created_at))::float8 as dispatched,
       turn_messages.message
from turns
join sessions on sessions.id = turns.session_id
join agents on agents.id = sessions.agent_id
join spaces on spaces.id = agents.space_id
left join turn_messages on turn_messages.turn_id = turns.id
where turns.id = @id;

-- name: SandboxCaller :one
-- An active session can still read its tasks without a unique parent.
with caller as materialized (select aviary_caller(@session_id::uuid)::uuid as id)
select caller.id as parent, coalesce(t.root_turn_id, caller.id)::uuid as root
from caller left join turns t on t.id = caller.id
where caller.id is not null;

-- name: RunningProvider :one
-- A session can use its owner's credentials even when several turns could
-- have made the call. Only an unambiguous caller may delegate.
with caller as materialized (select aviary_caller(@session_id::uuid)::uuid as id)
select caller.id as turn_id, sessions.agent_id, coalesce(sessions.sandbox, '')::text as sandbox, spaces.name as space,
       sessions.owner_issuer, sessions.owner_subject,
       sqlc.embed(providers)
from sessions cross join caller
join agents on agents.id = sessions.agent_id
join spaces on spaces.id = agents.space_id
join providers on providers.id = agents.provider_id
where sessions.id = @session_id and sessions.ended_at is null and caller.id is not null;

-- name: RunningMcpServer :one
-- A session override takes precedence over the agent's MCP configuration.
with caller as materialized (select aviary_caller(@session_id::uuid)::uuid as id)
select caller.id as turn_id, sessions.agent_id, coalesce(sessions.sandbox, '')::text as sandbox, spaces.name as space,
       sessions.owner_issuer, sessions.owner_subject,
       sqlc.embed(mcp_servers)
from sessions cross join caller
join agents on agents.id = sessions.agent_id
join spaces on spaces.id = agents.space_id
join mcp_servers on mcp_servers.space_id = agents.space_id
left join agent_mcp_servers on agent_mcp_servers.agent_id = sessions.agent_id
  and agent_mcp_servers.mcp_server_id = mcp_servers.id
left join session_mcp_servers on session_mcp_servers.session_id = sessions.id
  and session_mcp_servers.mcp_server_id = mcp_servers.id
where sessions.id = @session_id and sessions.ended_at is null and caller.id is not null
  and mcp_servers.id = @server_id
  and coalesce(session_mcp_servers.enabled, agent_mcp_servers.agent_id is not null);

-- name: SandboxOrigin :one
-- Attribute a sandbox request to the dispatched turn unless background
-- work makes it necessary to reconcile more than one possible origin.
select coalesce(sessions.sandbox, '')::text as sandbox, sessions.agent_id, spaces.name as space,
       exists (select 1 from worker_places p where p.session_id = sessions.id
               and p.workspace_uid = sessions.sandbox_uid and p.expires_at > now()) as held,
       coalesce(case when r.session_id is null then turns.id else aviary_caller(sessions.id) end,
                '00000000-0000-0000-0000-000000000000')::uuid as turn_id,
       (turns.id is not null or r.session_id is not null)::boolean as active,
       sessions.owner_issuer, sessions.owner_subject
from sessions
join agents on agents.id = sessions.agent_id
join spaces on spaces.id = agents.space_id
left join turns on turns.session_id = sessions.id and turns.ended_at is null and turns.state <> 'queued'
left join session_receivers r on r.session_id = sessions.id and r.listening and (r.busy or greatest(r.tail_until, r.model_until) > now())
where sessions.id = @session_id;

-- name: StartTurn :one
-- Lock the session before the turn and its predecessors. The stream-only
-- writer has no revision and can only start a turn without a checkpoint.
with parent as (
    select s.id from sessions s join turns t on t.session_id = s.id
    where t.id = @turn_id for no key update of s
)
update turns set started_at = statement_timestamp(), record_revision = record_revision + 1,
       recorded_seq = @through::bigint, generated_bytes = @generated_bytes::bigint,
       last_output_seq = @last_output::bigint,
       record_digest = sqlc.narg(digest)::bytea,
       replay_through = case when @through::bigint >= replay_through then 0 else replay_through end
from parent
where turns.id = @turn_id and turns.session_id = parent.id and state = 'running'
  and started_at is null and ended_at is null and failure_reason is null
  and writer_id = @writer::uuid and recorded_seq = @previous_seq::bigint
  and (not replay_finished or @through::bigint < replay_through)
  and (last_output_seq = @last_output::bigint or recorded_seq < @last_output::bigint)
  and record_revision = @revision::bigint
returning turns.session_id, turns.seq, turns.record_revision,
          coalesce(extract(epoch from statement_timestamp() - dispatched_at), 0)::float8 as startup;

-- name: TurnSeq :one
-- Returns the sequence number of the session's turn.
select seq from turns where id = @id and session_id = @session_id;

-- name: ForgetTurns :exec
-- Records that the agent of the session no longer remembers the turns that
-- its harness had between the sequence numbers, also those of which it
-- remembered a part.
update turns set forgotten_at = coalesce(forgotten_at, now()), forgotten_after = null
where session_id = @session_id and seq > @after::integer and seq < @before::integer
  and started_at is not null and (forgotten_at is null or forgotten_after is not null);

-- name: ForgetTurnAfter :exec
-- Records that the agent remembers the turn only up to its approval request
-- @request, or that it forgot the turn if @request is null, unless it has
-- already forgotten the turn. A turn that ended before the request had an
-- outcome never went on from there.
update turns set forgotten_at = now(), forgotten_after = sqlc.narg(request)
where id = @id and forgotten_at is null
  and not exists (select 1 from turn_requests r
                  where r.turn_id = @id and r.request_id = sqlc.narg(request) and r.resolved_seq is null);

-- name: Waited :one
-- Returns the seconds that the turn has waited for people, including the
-- wait that goes on.
select (waited + coalesce(extract(epoch from now() - waiting_since), 0))::float8 as waited
from turns where id = @id;

-- name: CancelTurn :one
-- Ends a queued turn at once, and only requests cancellation of a dispatched
-- one. The first request names who made it, if anyone did.
update turns set
       state = case when state = 'queued' then 'cancelled' else state end,
       status_changed_at = case when failure_reason is null
                                then greatest(status_changed_at, date_trunc('milliseconds', statement_timestamp()))
                                else status_changed_at end,
       ended_at = case when state = 'queued' then now() end,
       cancelled_by_issuer = sqlc.narg(by_issuer)::text,
       cancelled_by_subject = sqlc.narg(by_subject)::text,
       record_revision = record_revision + 1,
       cancel_requested_at = now()
where id = @id and ended_at is null and cancel_requested_at is null
returning *;

-- name: ExpireTurns :many
-- Expires the queued turns that are next in their sessions and have waited
-- longer than the seconds, as NextTurns counts the wait.
update turns set state = 'expired', ended_at = now(),
       status_changed_at = greatest(status_changed_at, date_trunc('milliseconds', now()))
where state = 'queued'
  and not exists (select 1 from turns ahead
                  where ahead.session_id = turns.session_id and ahead.ended_at is null and ahead.seq < turns.seq)
  and greatest(created_at, (select max(earlier.ended_at) from turns earlier
                            where earlier.session_id = turns.session_id and earlier.seq < turns.seq))
      < now() - make_interval(secs => @seconds::float8)
returning *;

-- name: EndTurn :one
-- The usage trigger updates the session. Lock it first, then decide
-- cancellation from the locked turn.
with parent as (
    select s.id from sessions s join turns t on t.session_id = s.id
    where t.id = @id for no key update of s
), ending as (
    select t.id, @unknown::bool and t.failure_reason is not null as keep_failure,
           t.control_deadline, (t.stop_control_seq is not null)::boolean as stopping,
           case
               -- A terminal output_limit event confirms the Runner stopped itself.
               when @reason::text = 'output_limit' and @through::bigint > t.recorded_seq then 'failed'
               when t.limit_reason is not null and @stop_reason::text in ('', 'cancelled') then 'limited'
               when t.cancel_requested_at is not null and @stop_reason::text in ('', 'cancelled') then 'cancelled'
               when @stop_reason::text <> '' then 'completed'
               else 'failed'
           end as result
    from turns t join parent on parent.id = t.session_id
    where t.id = @id and t.ended_at is null and t.writer_id = @writer::uuid
      and t.recorded_seq = @previous_seq::bigint
      -- Only a terminal event advances the checkpoint at finish.
      and case
          when @through::bigint = t.recorded_seq then true
          when t.replay_finished then @through::bigint = t.replay_through
          else @through::bigint > t.replay_through
      end
      and (t.last_output_seq = @last_output::bigint or t.recorded_seq < @last_output::bigint)
      and t.record_revision = @revision::bigint
      and (t.state = 'running' or (t.state = 'dispatching' and @through::bigint = 0
           and @stop_reason::text = '' and not @unknown::bool))
    for no key update of t
)
update turns set ended_at = statement_timestamp(), state = case ending.result when 'limited' then 'failed' else ending.result end,
       control_deadline = null, stop_control_seq = null,
       status_changed_at = greatest(status_changed_at, date_trunc('milliseconds', clock_timestamp())),
       writer_id = null, record_revision = turns.record_revision + 1,
       recorded_seq = @through::bigint, generated_bytes = @generated_bytes::bigint,
       last_output_seq = @last_output::bigint,
       record_digest = sqlc.narg(digest)::bytea,
       replay_through = 0, replay_finished = false, outcome_unknown = @unknown::bool,
       record_incomplete = turns.record_incomplete or @incomplete::bool
           or turns.replay_through > @through::bigint
           or (turns.replay_through > 0 and turns.replay_through = turns.recorded_seq),
       stop_reason = case when ending.result <> 'limited' then nullif(@stop_reason::text, '') end,
       total_tokens = @total_tokens, input_tokens = @input_tokens, output_tokens = @output_tokens,
       thought_tokens = @thought_tokens, cached_read_tokens = @cached_read_tokens, cached_write_tokens = @cached_write_tokens,
       failure_reason = case when ending.keep_failure then turns.failure_reason
                             when ending.result = 'limited' then turns.limit_reason
                             when ending.result = 'failed' or @unknown::bool then @reason::text end,
       failure_message = case when ending.keep_failure then turns.failure_message
                              when ending.result = 'limited' then turns.limit_message
                              when ending.result = 'failed' or @unknown::bool then nullif(@message::text, '') end,
       failure_data = case when ending.keep_failure then turns.failure_data
                           when ending.result = 'failed' or @unknown::bool then sqlc.narg(data)::jsonb::json end,
       waited = turns.waited + coalesce(extract(epoch from statement_timestamp() - turns.waiting_since), 0)::float8,
       waiting_since = null
from ending
where turns.id = ending.id and turns.ended_at is null
returning sqlc.embed(turns), ending.stopping, ending.control_deadline;

-- name: FinishStopStatus :one
-- The session triggers or final items can have waited past the deadline.
update turns set status_changed_at = date_trunc('milliseconds', statement_timestamp())
where id = @id and @deadline::timestamptz <= statement_timestamp()
  and status_changed_at < date_trunc('milliseconds', @deadline::timestamptz)
returning status_changed_at;

-- name: ListSpaces :many
select * from spaces where deleted_at is null order by name;

-- name: GetSpace :one
select * from spaces where id = @id;

-- name: GetSpaceNamed :one
select * from spaces where name = @name and deleted_at is null;

-- name: CreateSpace :one
insert into spaces (id, name, atespace) values (@id, @name, @atespace) returning *;

-- name: DeleteSpace :exec
update spaces set deleted_at = now() where id = @id and deleted_at is null;

-- name: DeletedSpaces :many
-- Lists the deleted spaces in which something may be left.
select * from spaces where deleted_at is not null and emptied_at is null order by deleted_at;

-- name: EmptySpace :exec
update spaces set emptied_at = now() where id = @id;

-- name: SpaceAtespaces :many
-- Lists the atespaces in which a space may have sandboxes.
select atespace::text from spaces where atespace is not null and emptied_at is null order by atespace;

-- name: UnfinishedTurnsOfSpace :many
select turns.id from turns
join sessions on sessions.id = turns.session_id
join agents on agents.id = sessions.agent_id
where agents.space_id = @space_id and turns.ended_at is null;

-- name: CountSandboxesOfSpace :one
-- Keep the atespace until cleanup has removed the last sandbox.
select (count(*) + (select count(*) from session_cleanup c where c.space_id = @space_id and c.file_id is null))::bigint
from sessions
join agents on agents.id = sessions.agent_id
where agents.space_id = @space_id and sessions.sandbox is not null;

-- name: CreateFile :one
-- Reserve even an empty upload. Either both records commit or neither does.
with decision as (
    select aviary_allocate(coalesce(sqlc.narg(uploader_issuer)::text, ''), coalesce(sqlc.narg(uploader_subject)::text, ''),
        sqlc.arg(metadata)::bigint, sqlc.arg(size)::bigint, sqlc.arg(max_records)::bigint, sqlc.arg(max_files)::bigint,
        sqlc.arg(action_rate)::bigint, sqlc.arg(byte_rate)::bigint, false)::text as refusal
), created as (
    insert into files (id, agent_id, name, media_type, size, uploader_issuer, uploader_subject, upload_until)
    select sqlc.arg(id)::uuid, sqlc.arg(agent_id)::uuid, sqlc.arg(name)::text, sqlc.arg(media_type)::text, sqlc.arg(size),
           sqlc.narg(uploader_issuer), sqlc.narg(uploader_subject),
           case when sqlc.arg(seconds)::float8 > 0 then clock_timestamp() + make_interval(secs => sqlc.arg(seconds)) end
    from decision where refusal = ''
    returning *
), charged as (
    insert into file_storage (file_id, issuer, subject, bytes, metadata)
    select id, coalesce(uploader_issuer, ''), coalesce(uploader_subject, ''), size, sqlc.arg(metadata)
    from created
)
select refusal from decision;

-- name: RenewUpload :execrows
update files set upload_until = case when @seconds::float8 > 0 then clock_timestamp() + make_interval(secs => @seconds) end
where id = @id and upload_until > clock_timestamp();

-- name: GetFiles :many
-- Returns the files, each with the space of its agent and the session of the
-- turn whose message named it first, if one did.
select sqlc.embed(files), agents.space_id, turns.session_id
from files
join agents on agents.id = files.agent_id
left join turns on turns.id = files.turn_id
where files.id = any(@ids::uuid[]);

-- name: NameFiles :execrows
-- Concurrent messages may name overlapping sets in different orders.
with available as (
    select id from files where id = any(@ids::uuid[]) and turn_id is null and upload_until is null
    order by id for update
)
update files set turn_id = @turn_id from available where files.id = available.id;

-- name: ListUnnamedFiles :many
-- Lists the files that no message named before the time, the oldest first.
select files.id, agents.space_id
from files
join agents on agents.id = files.agent_id
where files.turn_id is null and files.created_at < @before
order by files.created_at
limit @max;

-- name: DeleteUnnamedFile :execrows
delete from files where id = @id and turn_id is null
    and (upload_until is null or upload_until <= clock_timestamp());

-- name: AllocateTurnStorage :one
-- A preview avoids generating WAL on every retry after exhaustion.
-- Only the preview supplies a message. Admission uses its stored size.
select aviary_allocate(sqlc.arg(issuer)::text, sqlc.arg(subject)::text,
    sqlc.arg(records)::bigint + coalesce(octet_length(sqlc.narg(message)::jsonb::text), 0), 0,
    sqlc.arg(max_records)::bigint, 0, sqlc.arg(action_rate)::bigint, sqlc.arg(byte_rate)::bigint,
    sqlc.narg(message)::jsonb is not null, sqlc.arg(lock_queue)::boolean)::text as refusal;

-- name: ChargeTurn :one
-- Use the bytes actually stored after jsonb normalization.
insert into turn_storage (turn_id, issuer, subject, bytes)
values (sqlc.arg(turn_id), sqlc.arg(issuer), sqlc.arg(subject), sqlc.arg(base)::bigint +
    coalesce((select octet_length(message::text) from turn_messages where turn_id = sqlc.arg(turn_id)), 0))
returning bytes;

-- name: ReleaseFile :exec
delete from file_storage where file_id = sqlc.arg(file_id);
