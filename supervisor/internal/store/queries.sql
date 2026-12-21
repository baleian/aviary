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
insert into agents (id, space_id, name, description, harness, instructions, provider_id, model, a2ui)
values (@id, @space_id, @name, @description, @harness, @instructions, @provider_id::uuid, @model, @a2ui)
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
       provider_id = @provider_id::uuid, model = @model, a2ui = @a2ui, updated_at = now()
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
-- Reports whether a session of the agent has an unfinished turn.
select exists (select 1 from turns join sessions on sessions.id = turns.session_id
               where sessions.agent_id = @agent_id and turns.ended_at is null);

-- name: EndAgentSessions :many
update sessions set ended_at = now(), end_reason = 'agent_deleted'
where agent_id = @agent_id and ended_at is null
returning *;

-- name: DeleteAgent :one
update agents set deleted_at = now(), provider_id = null where id = @id returning *;

-- name: ExpireAgentSnapshots :exec
-- Has the kept snapshots of the agent's sessions deleted, since the sessions
-- can no longer be forked.
update sessions set snapshot_until = now()
where agent_id = @agent_id and snapshot is not null and snapshot_until > now();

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
insert into sessions (id, agent_id, parent_id, root_id, depth, owner_issuer, owner_subject)
select @id::uuid, agents.id, sqlc.narg(parent_id)::uuid, sqlc.narg(root_id)::uuid, @depth::integer,
       sqlc.narg(owner_issuer)::text, sqlc.narg(owner_subject)::text
from agents
where agents.id = @agent_id and agents.deleted_at is null
for key share
returning *;

-- name: GetSession :one
select * from sessions where id = @id;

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
-- Ends the session unless it has an unfinished turn. An empty reason is
-- stored as null.
update sessions set ended_at = now(), end_reason = nullif(sqlc.arg(reason)::text, '')
where sessions.id = @id
  and not exists (select 1 from turns where turns.session_id = sessions.id and turns.ended_at is null)
returning *;

-- name: ListSessions :many
-- Lists the sessions of the agents with IDs below @before, newest first: IDs
-- increase with creation time. The sessions of each agent are read from an
-- index, no more of them than the page holds.
select listed.* from unnest(@agent_ids::uuid[]) as agent(id)
cross join lateral (select * from sessions where sessions.agent_id = agent.id and sessions.id < @before
                    order by sessions.id desc limit @count) as listed
order by listed.id desc limit @count;

-- name: ListOwnedSessions :many
-- Lists the owner's sessions of the agents with IDs below @before, newest
-- first, as ListSessions does.
select listed.* from unnest(@agent_ids::uuid[]) as agent(id)
cross join lateral (select * from sessions where sessions.agent_id = agent.id and sessions.owner_subject = @owner_subject
                    and sessions.owner_issuer = @owner_issuer and sessions.id < @before
                    order by sessions.id desc limit @count) as listed
order by listed.id desc limit @count;

-- name: ListActiveSessions :many
-- Lists the sessions of the agents that come after (@active_before, @before)
-- in the order of (active_at, id), the latest active first, as ListSessions
-- does.
select listed.* from unnest(@agent_ids::uuid[]) as agent(id)
cross join lateral (select * from sessions where sessions.agent_id = agent.id
                    and (sessions.active_at, sessions.id) < (@active_before::timestamptz, @before::uuid)
                    order by sessions.active_at desc, sessions.id desc limit @count) as listed
order by listed.active_at desc, listed.id desc limit @count;

-- name: ListOwnedActiveSessions :many
-- Lists the owner's sessions of the agents as ListActiveSessions does.
select listed.* from unnest(@agent_ids::uuid[]) as agent(id)
cross join lateral (select * from sessions where sessions.agent_id = agent.id and sessions.owner_subject = @owner_subject
                    and sessions.owner_issuer = @owner_issuer
                    and (sessions.active_at, sessions.id) < (@active_before::timestamptz, @before::uuid)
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
                    order by sessions.active_at desc, sessions.id desc limit @count) as listed
order by listed.active_at desc, listed.id desc limit @count;

-- name: ListEndedSessions :many
-- Lists the sessions of the agents that have ended, as ListSessions does.
select listed.* from unnest(@agent_ids::uuid[]) as agent(id)
cross join lateral (select * from sessions where sessions.agent_id = agent.id and sessions.ended_at is not null
                    and sessions.id < @before
                    order by sessions.id desc limit @count) as listed
order by listed.id desc limit @count;

-- name: ListOwnedEndedSessions :many
-- Lists the owner's sessions of the agents that have ended, as
-- ListOwnedSessions does.
select listed.* from unnest(@agent_ids::uuid[]) as agent(id)
cross join lateral (select * from sessions where sessions.agent_id = agent.id and sessions.owner_subject = @owner_subject
                    and sessions.owner_issuer = @owner_issuer and sessions.ended_at is not null and sessions.id < @before
                    order by sessions.id desc limit @count) as listed
order by listed.id desc limit @count;

-- name: ListEndedActiveSessions :many
-- Lists the sessions of the agents that have ended, as ListActiveSessions
-- does.
select listed.* from unnest(@agent_ids::uuid[]) as agent(id)
cross join lateral (select * from sessions where sessions.agent_id = agent.id and sessions.ended_at is not null
                    and (sessions.active_at, sessions.id) < (@active_before::timestamptz, @before::uuid)
                    order by sessions.active_at desc, sessions.id desc limit @count) as listed
order by listed.active_at desc, listed.id desc limit @count;

-- name: ListOwnedEndedActiveSessions :many
-- Lists the owner's sessions of the agents that have ended, as
-- ListOwnedActiveSessions does.
select listed.* from unnest(@agent_ids::uuid[]) as agent(id)
cross join lateral (select * from sessions where sessions.agent_id = agent.id and sessions.owner_subject = @owner_subject
                    and sessions.owner_issuer = @owner_issuer and sessions.ended_at is not null
                    and (sessions.active_at, sessions.id) < (@active_before::timestamptz, @before::uuid)
                    order by sessions.active_at desc, sessions.id desc limit @count) as listed
order by listed.active_at desc, listed.id desc limit @count;

-- name: ListSessionsByStatus :many
-- Take at most one page per agent and status using the activity index.
-- Only the final page needs full session records.
select s.* from (
    select part.* from unnest(@agent_ids::uuid[]) as agent(id)
    cross join (select distinct unnest(@statuses::text[]) as status) as wanted
    cross join lateral (
        select st.session_id, st.active_at from session_status st
        where st.agent_id = agent.id and st.status = wanted.status
          and (sqlc.narg(owner_subject)::text is null
               or (st.owner_subject = sqlc.narg(owner_subject) and st.owner_issuer = sqlc.narg(owner_issuer)))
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
       (case when recent.ended_at is not null then 'ended' else coalesce(st.status, 'unknown') end)::text as status,
       coalesce(st.status = 'waiting' and (@all_answers::boolean or
           (st.owner_issuer = @issuer::text and st.owner_subject = @subject::text)), false)::boolean as needs_response
from unnest(@agent_ids::uuid[]) as agent(id)
cross join lateral (
    select s.id, s.agent_id, s.title, s.active_at, s.ended_at from sessions s
    where s.agent_id = agent.id and (not @mine::boolean or (s.owner_issuer = @issuer::text and s.owner_subject = @subject::text))
    order by s.active_at desc, s.id desc limit @per_agent
) recent
left join session_status st on st.session_id = recent.id
order by recent.agent_id, recent.active_at desc, recent.id desc;

-- name: SessionStats :many
-- One snapshot for the entire scope, including agents with no sessions.
-- Omit the period to read just the current counts and latest activity.
with live as (
    select st.agent_id, count(*) as opened,
           count(*) filter (where st.status = 'waiting') as waiting,
           count(*) filter (where st.status = 'waiting' and (@all_answers::boolean or
               (st.owner_issuer = @issuer::text and st.owner_subject = @subject::text))) as needs_response,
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
), received as (
    select s.agent_id, count(*) as requests, count(distinct t.session_id) as distinct_sessions,
           count(*) filter (where t.state = 'failed') as failed_requests,
           count(*) filter (where t.waiting_since is not null and t.ended_at is null
                            and t.cancel_requested_at is null and t.failure_reason is null) as waiting_requests,
           count(t.total_tokens) filter (where t.ended_at is not null) as reported,
           sum(t.total_tokens) filter (where t.ended_at is not null) as tokens,
           sum(t.input_tokens) filter (where t.ended_at is not null and t.total_tokens is not null) as inputs,
           sum(t.output_tokens) filter (where t.ended_at is not null and t.total_tokens is not null) as outputs
    from turns t join sessions s on s.id = t.session_id
    where s.agent_id = any(@agent_ids::uuid[]) and t.created_at >= sqlc.narg(since)
      and t.created_at < coalesce(sqlc.narg(until), statement_timestamp())
      -- Copies keep the original timestamps, before the fork was created,
      -- even after deleting the source has cleared forked_from.
      and t.created_at >= s.created_at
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
       coalesce(live.idle, 0)::bigint as idle, coalesce(ended.ended_sessions, 0)::bigint as ended_sessions,
       coalesce(received.requests, 0)::bigint as requests, coalesce(received.distinct_sessions, 0)::bigint as distinct_sessions,
       coalesce(received.failed_requests, 0)::bigint as failed_requests,
       coalesce(received.waiting_requests, 0)::bigint as waiting_requests,
       coalesce(received.reported, 0)::bigint as reported, coalesce(received.tokens, 0)::bigint as tokens,
       coalesce(received.inputs, 0)::bigint as inputs, coalesce(received.outputs, 0)::bigint as outputs
from unnest(@agent_ids::uuid[]) as agent(id)
left join live on live.agent_id = agent.id
left join ended on ended.agent_id = agent.id
left join received on received.agent_id = agent.id
order by agent.id;

-- name: ListSessionFiles :many
-- Lists the files that the messages of the session's turns named, each with
-- the space of its agent.
select files.id, agents.space_id
from turns
join files on files.turn_id = turns.id
join agents on agents.id = files.agent_id
where turns.session_id = @session_id;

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
-- Take the related session rows before releasing storage. This includes
-- forks, which ON DELETE SET NULL would otherwise update after the account.
with related as (
    select id from sessions
    where parent_id = @source::uuid or root_id = @source::uuid or forked_from = @source::uuid
    order by id for no key update
)
update sessions s set parent_id = nullif(s.parent_id, @source::uuid),
    root_id = nullif(s.root_id, @source::uuid), forked_from = nullif(s.forked_from, @source::uuid)
from related where s.id = related.id;

-- name: DeleteSession :exec
-- Retention may have tagged the sandbox under its own name before
-- the session could record its snapshot.
with removed as (
    delete from sessions where sessions.id = @id returning id, agent_id, sandbox, sandbox_uid, snapshot
)
insert into session_cleanup (session_id, space_id, sandbox, sandbox_uid, snapshot)
select removed.id, agents.space_id, removed.sandbox, removed.sandbox_uid, coalesce(removed.snapshot, removed.sandbox)
from removed join agents on agents.id = removed.agent_id
where removed.sandbox is not null or removed.snapshot is not null;

-- name: QueueForkCleanup :many
-- Reserve the first attempt for the caller. Only a temporary tag remains
-- after a successful fork.
insert into session_cleanup (session_id, space_id, sandbox, sandbox_uid, snapshot, fork_source, file_id, retry_at)
select @session_id::uuid, @space_id::uuid, nullif(@sandbox::text, ''), nullif(@uid::text, ''),
       nullif(@tag::text, ''), nullif(@fork_source::text, ''), null::uuid, now() + make_interval(secs => @seconds::float8)
returning *;

-- name: IdentifyForkSandbox :one
-- Give the UID-bound deletion a new ID. A late acknowledgement of
-- the lookup cannot discard a failed deletion.
with identified as (
    delete from session_cleanup where session_cleanup.id = @id and fork_source is not null
    returning session_id, space_id, snapshot, retry_at
)
insert into session_cleanup (session_id, space_id, sandbox, sandbox_uid, snapshot, retry_at)
select session_id, space_id, @name::text, @uid::text, snapshot, retry_at from identified
returning *;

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

-- name: KeepSnapshot :exec
-- Records the tag that keeps the snapshot of the session's sandbox, for the
-- seconds from now.
update sessions set snapshot = @snapshot::text, snapshot_until = now() + make_interval(secs => @seconds::float8)
where id = @id;

-- name: ListExpiredSnapshots :many
-- Lists the sessions whose snapshots are no longer kept, the longest expired
-- first.
select id, snapshot::text as snapshot from sessions
where snapshot is not null and snapshot_until <= now()
order by snapshot_until limit @max;

-- name: ForgetSnapshot :exec
-- Removes the snapshot from the session if it is still the one.
update sessions set snapshot = null, snapshot_until = null where id = @id and snapshot = @snapshot::text;

-- name: ForkPoint :one
select coalesce(max(seq), 0)::integer as seq,
       (count(*) filter (where ended_at is null))::integer as unfinished
from turns where session_id = @session_id;

-- name: ListTurnIDs :many
-- Lists the IDs of the session's turns up to the seq, in order.
select id from turns where session_id = @session_id and seq <= @seq::integer order by seq;

-- name: CreateFork :one
-- Opens a session of the source's agent, with @title or the source's title
-- and the source's usage, that was forked from it.
insert into sessions (id, agent_id, title, sandbox, sandbox_uid, sandbox_state, owner_issuer, owner_subject, forked_from,
                      total_tokens, input_tokens, output_tokens, thought_tokens, cached_read_tokens, cached_write_tokens)
select @id::uuid, source.agent_id, coalesce(sqlc.narg(title)::text, source.title), @sandbox::text, @uid::text, 'asleep',
       sqlc.narg(owner_issuer)::text, sqlc.narg(owner_subject)::text, source.id, source.total_tokens,
       source.input_tokens, source.output_tokens, source.thought_tokens, source.cached_read_tokens,
       source.cached_write_tokens
from sessions as source where source.id = @source
returning *;

-- name: CopyTurns :exec
-- Copies turns into the session, each under the ID that @to_ids pairs with
-- its ID in @from_ids. Copy the newest first so that older copies do
-- not each replace the session's status.
insert into turns (id, session_id, seq, state, status_changed_at, created_at, dispatched_at, started_at, cancel_requested_at, ended_at,
                   waiting_since, waited, stop_reason, failure_reason, failure_message, failure_data,
                   total_tokens, input_tokens, output_tokens, thought_tokens, cached_read_tokens, cached_write_tokens,
                   sender_issuer, sender_subject, cancelled_by_issuer, cancelled_by_subject,
                   record_incomplete, outcome_unknown, copied_after_grant, forgotten_at, forgotten_after)
select copied.id, @session_id::uuid, turns.seq, turns.state, turns.status_changed_at, turns.created_at, turns.dispatched_at, turns.started_at,
       turns.cancel_requested_at, turns.ended_at, turns.waiting_since, turns.waited, turns.stop_reason,
       turns.failure_reason, turns.failure_message, turns.failure_data, turns.total_tokens, turns.input_tokens,
       turns.output_tokens, turns.thought_tokens, turns.cached_read_tokens, turns.cached_write_tokens,
       turns.sender_issuer, turns.sender_subject, turns.cancelled_by_issuer, turns.cancelled_by_subject,
       turns.record_incomplete, turns.outcome_unknown,
       turns.execution_id is not null or turns.copied_after_grant, turns.forgotten_at, turns.forgotten_after
from unnest(@from_ids::uuid[]) with ordinality as source(id, n)
join unnest(@to_ids::uuid[]) with ordinality as copied(id, n) on copied.n = source.n
join turns on turns.id = source.id
order by turns.seq desc;

-- name: CopyTurnMessages :exec
-- Only a part's URL names a file. Later messages can name the same file again.
with paths as (
    select jsonb_object_agg(@file_path::text || source.id::text, @file_path::text || copied.id::text) as urls
    from unnest(@from_files::uuid[]) with ordinality as source(id, n)
    join unnest(@to_files::uuid[]) with ordinality as copied(id, n) on copied.n = source.n
)
insert into turn_messages (turn_id, message)
select copied.id, case
    when paths.urls is not null and jsonb_typeof(m.message::jsonb -> 'parts') = 'array'
         and jsonb_path_exists(m.message::jsonb, '$.parts[*].url') then (
        select jsonb_set(m.message::jsonb, '{parts}', jsonb_agg(
            coalesce(jsonb_set(p.part, '{url}', paths.urls -> (p.part ->> 'url')), p.part)
            order by p.n))
        from jsonb_array_elements(m.message::jsonb -> 'parts') with ordinality as p(part, n)
    )
    else m.message::jsonb
end::json
from unnest(@from_ids::uuid[]) with ordinality as source(id, n)
join unnest(@to_ids::uuid[]) with ordinality as copied(id, n) on copied.n = source.n
join turn_messages as m on m.turn_id = source.id
cross join paths;

-- name: CopyTurnItems :exec
with copies as (
    select source.id as original, copied.id as copy_id
    from unnest(@from_ids::uuid[]) with ordinality as source(id, n)
    join unnest(@to_ids::uuid[]) with ordinality as copied(id, n) on copied.n = source.n
), items as (
    insert into turn_items (turn_id, seq, item, message_id, sources)
    select copy_id, seq, item, message_id, sources from copies join turn_items on turn_id = original
)
insert into turn_segments (turn_id, seq, field, generation, start_byte, body, digest)
select copy_id, seq, field, generation, start_byte, body, digest from copies join turn_segments on turn_id = original;

-- name: CopyFiles :exec
-- Copies files under the IDs that @to_ids pairs with theirs, each named first
-- by the turn that @to_turns pairs with its turn.
insert into files (id, agent_id, name, media_type, size, uploader_issuer, uploader_subject, created_at, turn_id)
select copied.id, files.agent_id, files.name, files.media_type, files.size, files.uploader_issuer,
       files.uploader_subject, files.created_at, turned.id
from unnest(@from_ids::uuid[]) with ordinality as source(id, n)
join unnest(@to_ids::uuid[]) with ordinality as copied(id, n) on copied.n = source.n
join files on files.id = source.id
join unnest(@from_turns::uuid[]) with ordinality as named(id, n) on named.id = files.turn_id
join unnest(@to_turns::uuid[]) with ordinality as turned(id, n) on turned.n = named.n;

-- name: CopySessionMcpServers :exec
insert into session_mcp_servers (session_id, mcp_server_id, enabled)
select @to_session::uuid, source.mcp_server_id, source.enabled
from session_mcp_servers as source where source.session_id = @from_session;

-- name: SetSessionActive :execrows
-- Queue concurrent submissions on a stable session key. Waiting on the
-- row alone can make a writer wait again for each new version of the row.
update sessions set active_at = greatest(active_at, now())
from pg_advisory_xact_lock(hashtextextended('aviary:session:' || (@id::uuid)::text, 0))
where id = @id;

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
    insert into turns (id, session_id, seq, state, sender_issuer, sender_subject)
    select @id::uuid, sessions.id,
           (select coalesce(max(seq), 0) + 1 from turns where session_id = sessions.id),
           'queued', sqlc.narg(sender_issuer)::text, sqlc.narg(sender_subject)::text
    from sessions where sessions.id = @session_id and sessions.ended_at is null
    returning *
), sent as (
    insert into turn_messages (turn_id, message, submission_key)
    select id, sqlc.narg(message)::jsonb::json, sqlc.narg(submission_key)::bytea
    from queued where sqlc.narg(message)::jsonb is not null
)
select * from queued;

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

-- name: GetTurnMessage :one
select message from turn_messages where turn_id = @turn_id;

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
), ready as (
    select t.id, t.dispatched_at from turns t join actor on actor.id = t.session_id
    where t.id = @id and t.writer_id = @writer::uuid and t.record_revision = @revision
      and t.state = 'dispatching' and t.ended_at is null and t.cancel_requested_at is null
      and t.started_at is null and t.recorded_seq = 0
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
      and clock_timestamp() < t.dispatched_at + make_interval(secs => @seconds::float8)
);

-- name: EndedExecution :one
select exists (
    select 1 from turns where id = @id and session_id = @session_id and seq = @seq
      and ended_at is not null and ((@prepared::bool and execution_id is null) or execution_id = @execution::uuid)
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
-- An answer that still lacks confirmation shares the original deadline.
update turns t set replay_through = 0, record_revision = record_revision + 1,
       control_deadline = case when exists (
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

-- name: SessionStopping :one
select exists (select 1 from turns where session_id = @session_id and state = 'running'
               and ended_at is null and failure_reason is not null);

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
    update turns set recorded_seq = @through::bigint, last_output_seq = @last_output::bigint,
           record_digest = sqlc.narg(digest)::bytea,
           replay_through = case when @through::bigint >= replay_through then 0 else replay_through end,
           control_deadline = case
               -- A new question can pause MaxTurn before an earlier answer settles.
               when sqlc.narg(recovery_deadline)::timestamptz is not null and cancel_requested_at is null
                    and failure_reason is null and (replay_through > @through::bigint or exists (
                        select 1 from turn_requests r where r.turn_id = turns.id
                          and r.answered_at is not null and r.resolved_seq is null
                    )) then coalesce(control_deadline, sqlc.narg(recovery_deadline)::timestamptz)
               -- The request transition follows this update in the same transaction.
               when (replay_through = @through::bigint or (replay_through = 0 and @resolving::text <> ''))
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
    @seqs::integer[], @items::json[], @message_ids::text[], @manifests::jsonb[], @patches::integer[],
    @owners::integer[], @names::text[], @generations::bigint[], @offsets::bigint[], @bodies::bytea[], @digests::bytea[]);

-- name: UpsertTurnItems :exec
select aviary_save_items(@turn_id::uuid,
    @seqs::integer[], @items::json[], @message_ids::text[], @manifests::jsonb[], @patches::integer[],
    @owners::integer[], @names::text[], @generations::bigint[], @offsets::bigint[], @bodies::bytea[], @digests::bytea[]);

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

-- name: ListOpenTurnRequests :many
select r.* from turn_requests r join turns t on t.id = r.turn_id
where r.turn_id = @turn_id and r.resolved_seq is null
  and t.state = 'running' and t.ended_at is null and t.cancel_requested_at is null and t.failure_reason is null
order by r.request_seq;

-- name: FirstWaitingRequest :one
select r.request_id, r.request, coalesce(r.surface_id, '')::text as surface, t.status_changed_at
from turn_requests r join turns t on t.id = r.turn_id
where r.turn_id = @turn_id and r.resolved_seq is null and r.answered_at is null
  and t.state = 'running' and t.ended_at is null and t.cancel_requested_at is null and t.failure_reason is null
order by r.request_seq limit 1;

-- name: CreateTurnRequest :execrows
insert into turn_requests (turn_id, request_id, request_seq, item_seq, surface_id, request)
values (@turn_id, @request_id, @request_seq, @item_seq, nullif(@surface_id::text, ''), sqlc.narg(request)::json)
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
select record_revision from turns
where id = @id and state = 'running' and ended_at is null and cancel_requested_at is null and failure_reason is null
for update;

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
    returning r.turn_id, r.item_seq, r.request
), revised as (
    update turns set record_revision = record_revision + 1
    from accepted where turns.id = accepted.turn_id
)
select item_seq, request from accepted;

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
        where t.session_id = s.id and matches and remaining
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

-- name: HistoryWindow :one
-- Charge the fields of the first card and its lookahead. The reader
-- restores live indexes only for small, complete request histories.
with recursive selected as (
    select coalesce(sqlc.narg(task_ids)::uuid[], array(
        select t.id from turns t where t.session_id = @session_id and t.seq < @before::integer
        order by t.seq desc limit @count::int
    )) as ids
), page(id, n, used, due, partial) as (
    select null::uuid, 0, 0::bigint, false, false
    union all
    select t.id, p.n + 1, p.used + size.bytes,
           t.stop_control_seq is not null and t.control_deadline <= now()
               and t.status_changed_at < date_trunc('milliseconds', t.control_deadline),
           size.requests > sqlc.arg(card_bytes)::int or size.questions > sqlc.arg(card_items)::int
    from page p cross join selected s
    join turns t on t.id = s.ids[p.n + 1]
    cross join lateral (
        select coalesce(sum(octets), 0)::bigint as bytes,
               coalesce(sum(octets) filter (where question),0) as requests,
               count(*) filter (where question) as questions from (
            select octet_length(t.failure_message) as octets, false as question
            union all select octet_length(t.failure_data::text), false where @details::boolean
            union all select octet_length(m.message::text), false from turn_messages m where m.turn_id = t.id and @messages::boolean
            union all select octet_length(i.item::text)
                + coalesce((select sum((f.value->>'size')::bigint) from jsonb_each(i.sources) f), 0), false
                from (select item,sources from turn_items where turn_id = t.id and @items::boolean
                      order by seq limit (sqlc.arg(card_items)::int + 1)) i
            -- Even a status-only task can carry an approval's full arguments.
            union all select octet_length(r.request_id)::bigint
                + coalesce(octet_length(r.surface_id), 0) + coalesce(octet_length(r.request::text), 0)
                + coalesce(octet_length(r.answer_message_id), 0) + coalesce(octet_length(r.option_id), 0)
                + coalesce(octet_length(r.message::text), 0) + coalesce(octet_length(r.reply::text), 0)
                + coalesce(octet_length(r.answered_by::text), 0), true
            from (select r.request_id, r.surface_id, r.request, r.answer_message_id,
                         r.option_id, r.message, r.reply, r.answered_by
                  from turn_requests r
                  where r.turn_id = t.id and t.ended_at is null and t.state <> 'queued'
                    and (@items::boolean or (t.waiting_since is not null and t.cancel_requested_at is null
                         and t.failure_reason is null and r.resolved_seq is null and r.answered_at is null))
                  limit (sqlc.arg(card_items)::int + 1)) r
        ) records
    ) size
    where p.n < @count::int and p.used < @budget::bigint
      and (p.n = 0 or p.used + size.bytes <= @budget::bigint)
)
select array(select id from page where n > 0 order by n)::uuid[] as ids,
       (select max(used) from page)::bigint as bytes, now()::timestamptz as observed_at,
       array(select id from page where due)::uuid[] as due,
       array(select id from page where partial)::uuid[] as partial;

-- name: HasUnfinishedTurn :one
select exists (select 1 from turns where session_id = @session_id and ended_at is null);

-- name: ListTurns :many
select * from turns
where session_id = @session_id and seq < @before
order by seq desc limit @count;

-- name: ListTurnCards :many
-- Session lists need only the latest state and the waiting turn ID.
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
       t.forgotten_at, t.forgotten_after, t.control_deadline, t.execution_id, t.copied_after_grant, t.outcome_unknown,
       t.record_revision, t.last_output_seq, waiting.id as waiting_turn_id, now()::timestamptz as observed_at,
       case when @history and (t.ended_at is not null or @task_ids::uuid[] is not null) then coalesce((
           select i.seq from turn_items i where i.turn_id=t.id and i.item::text = '{"type":"message"}'
           order by i.seq desc limit 1
       ), 0) else 0 end::int as last_message_item,
       -- Distinguish one omitted surface from a collection without a count.
       array(select i.seq from turn_items i where @task_ids::uuid[] is not null
             and i.turn_id=t.id and i.item::text like '{"id":%,"type":"surface"}'
             order by i.seq desc limit 2)::int[] as result_surfaces,
       case when octet_length(m.message::text) <= 8192 then m.message end::json as message,
       coalesce(octet_length(m.message::text),0)::int as message_bytes, coalesce(m.preview,'')::text as preview,
       coalesce(m.surface_task,'')::text as surface_task,
       -- Only A2A history needs the unabridged sender ID. It can be as
       -- large as the input and is outside the session page budget.
       case when @task_ids::uuid[] is not null then coalesce(m.preview_message_id,'') else '' end::text as preview_message_id,
       coalesce(sender.name,'')::text as sender_name, coalesce(canceller.name,'')::text as canceller_name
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
left join turn_messages m on @history and not @omit_input::boolean and m.turn_id = t.id
left join people sender on @history and sender.issuer = t.sender_issuer and sender.subject = t.sender_subject
left join people canceller on @history and t.state = 'cancelled'
    and canceller.issuer = t.cancelled_by_issuer and canceller.subject = t.cancelled_by_subject
order by array_position(@task_ids::uuid[], t.id), t.seq desc;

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
select count(*) from turns where state = 'queued';

-- name: CountQueuedTurnsBySender :one
select count(*) as total,
       count(*) filter (where sender_issuer = @issuer::text and sender_subject = @subject::text) as by_sender
from turns where state = 'queued';

-- name: LockWorkerPlaces :exec
select pg_advisory_xact_lock(hashtextextended('aviary:worker:' || current_schema() || ':' ||
    @issuer::text || ':' || @subject::text, 0));

-- name: HasWorkerRoom :one
-- Count each sandbox once. Dispatched work owns its place across follower
-- changes. An answer alone cannot take a sleeping sandbox's place back.
with occupied as (
    select p.session_id from worker_places p
    where p.issuer = @issuer::text and p.subject = @subject::text and p.expires_at > now()
      and (p.workspace_uid is null or exists (
          select 1 from sessions w where w.id = p.session_id and w.sandbox_uid = p.workspace_uid
          and w.sandbox_state <> 'lost' and w.ended_at is null))
    union
    select t.session_id from turns t join sessions s on s.id = t.session_id
    where t.sender_issuer = @issuer::text and t.sender_subject = @subject::text
      and t.ended_at is null and t.state <> 'queued'
      and (t.state = 'dispatching' or s.sandbox_state is distinct from 'asleep' or t.failure_reason is not null)
)
select (count(*) < @places::int or count(*) filter (where session_id = @session_id::uuid) > 0)::boolean
from occupied;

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
    delete from worker_places
    where token = sqlc.narg(token)::uuid or (sqlc.narg(token)::uuid is null and expires_at <= now())
    returning session_id, workspace_uid, expires_at
), ends as (
    select session_id, workspace_uid, least(max(expires_at), clock_timestamp()) as used_until
    from released where workspace_uid is not null group by session_id, workspace_uid
)
update sessions set sandbox_used_until = greatest(sessions.sandbox_used_until, ends.used_until)
from ends where sessions.id = ends.session_id and sessions.sandbox_uid = ends.workspace_uid;

-- name: NextTurns :many
-- Take one head per sender before second heads, separately in each group.
-- A successful dispatch moves even an old backlog behind waiting peers
-- on the next read, including a read by another Supervisor.
with eligible as (
    select turns.id as turn_id, turns.session_id, agents.harness, coalesce(sessions.sandbox, '') as sandbox,
           coalesce(sessions.sandbox_uid, '') as sandbox_uid, coalesce(sessions.sandbox_state, '') as sandbox_state,
           coalesce(spaces.atespace, '')::text as atespace, next.since::timestamptz as queued_since,
           turns.sender_issuer, turns.sender_subject, coalesce(sessions.sandbox_state = 'awake', false) as awake,
           row_number() over (partition by coalesce(sessions.sandbox_state = 'awake', false), turns.sender_issuer, turns.sender_subject
                              order by next.since, turns.id) as round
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
                                           sessions.sandbox_used_until, workspace.until))::float8 as idle
from sessions
left join lateral (select max(p.expires_at) as until from worker_places p
                   where p.session_id = sessions.id and p.workspace_uid = sessions.sandbox_uid) as workspace on true
left join lateral (select turns.id, turns.state, turns.sender_issuer, turns.sender_subject, turns.waiting_since, turns.cancel_requested_at, turns.failure_reason,
                          turns.control_deadline, turns.replay_through from turns
                   where turns.session_id = sessions.id and turns.ended_at is null
                   order by turns.seq limit 1) as oldest on true
left join lateral (select turns.ended_at from turns
                   where turns.session_id = sessions.id order by turns.seq desc limit 1) as last on true
where sessions.sandbox is not null and sessions.sandbox_state = 'awake'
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
  and not exists (select 1 from worker_places p where p.session_id = sessions.id
                  and p.workspace_uid = sessions.sandbox_uid and p.expires_at > clock_timestamp())
  and (sandbox_sleep_lease_until is null or sandbox_sleep_lease_until <= clock_timestamp())
  and coalesce((select (@pressure::boolean and state = 'queued' and sender_subject is not null
                       and not exists (select 1 from worker_places p where p.turn_id = turns.id and p.expires_at > now()))
                       or waiting_since is not null and cancel_requested_at is null
                       and failure_reason is null and control_deadline is null and replay_through = 0
                       and not exists (select 1 from turn_requests r where r.turn_id = turns.id
                                       and r.answered_at is not null and r.resolved_seq is null)
                from turns where session_id = sessions.id and ended_at is null order by seq limit 1), true)
returning sandbox_sleep_lease_until;

-- name: EndSandboxSleep :one
-- A queued turn behind a user wait cannot run yet. Waking dispatch for
-- it would keep retrying the same busy sandbox to make room.
update sessions set sandbox_sleep_lease_until = null
where sessions.id = @id and sandbox_uid = @uid::text and sandbox_sleep_lease_until = @until::timestamptz
returning coalesce((select state = 'queued' from turns
                    where session_id = sessions.id and ended_at is null order by seq limit 1), false)::boolean as queued;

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
select id, coalesce(extract(epoch from now() - cancel_requested_at), 0)::float8 as cancelling,
       exists (
           select 1 from turn_requests r where r.turn_id = turns.id
             and r.answered_at is not null and r.resolved_seq is null
       ) as check_input,
       (failure_reason is not null and control_deadline <= now())::boolean as quarantined
from turns where ended_at is null and state in ('dispatching', 'running');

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

-- name: RunningTurn :one
select * from turns
where session_id = @session_id and ended_at is null and state = 'running' and cancel_requested_at is null and failure_reason is null;

-- name: RunningProvider :one
-- Returns the session's running turn, its agent and the agent's space, the
-- turn's sender, and the provider of the agent's model. An index of the
-- turns that have not ended serves it.
select turns.id as turn_id, sessions.agent_id, coalesce(sessions.sandbox, '')::text as sandbox, spaces.name as space,
       coalesce(turns.sender_issuer, '')::text as sender_issuer, coalesce(turns.sender_subject, '')::text as sender_subject,
       sqlc.embed(providers)
from turns
join sessions on sessions.id = turns.session_id
join agents on agents.id = sessions.agent_id
join spaces on spaces.id = agents.space_id
join providers on providers.id = agents.provider_id
where turns.session_id = @session_id and turns.ended_at is null and turns.state = 'running'
  and turns.cancel_requested_at is null and turns.failure_reason is null;

-- name: RunningMcpServer :one
-- Returns the session's running turn, its agent and the agent's space, the
-- turn's sender, and the MCP server, if the server is on in the session: if
-- the agent uses it and the session did not turn it off, or the session
-- turned it on.
select turns.id as turn_id, sessions.agent_id, coalesce(sessions.sandbox, '')::text as sandbox, spaces.name as space,
       coalesce(turns.sender_issuer, '')::text as sender_issuer, coalesce(turns.sender_subject, '')::text as sender_subject,
       sqlc.embed(mcp_servers)
from turns
join sessions on sessions.id = turns.session_id
join agents on agents.id = sessions.agent_id
join spaces on spaces.id = agents.space_id
join mcp_servers on mcp_servers.space_id = agents.space_id
left join agent_mcp_servers on agent_mcp_servers.agent_id = sessions.agent_id
  and agent_mcp_servers.mcp_server_id = mcp_servers.id
left join session_mcp_servers on session_mcp_servers.session_id = sessions.id
  and session_mcp_servers.mcp_server_id = mcp_servers.id
where turns.session_id = @session_id and turns.ended_at is null and turns.state = 'running'
  and turns.cancel_requested_at is null and turns.failure_reason is null
  and mcp_servers.id = @server_id
  and coalesce(session_mcp_servers.enabled, agent_mcp_servers.agent_id is not null);

-- name: SandboxOrigin :one
-- Returns the session's sandbox, its agent and the agent's space, whether a
-- person's command uses the sandbox, and the session's turn that has left the
-- queue and has not ended, if there is one, with its sender. The unique index
-- of such turns serves the join.
select coalesce(sessions.sandbox, '')::text as sandbox, sessions.agent_id, spaces.name as space,
       exists (select 1 from worker_places p where p.session_id = sessions.id
               and p.workspace_uid = sessions.sandbox_uid and p.expires_at > now()) as held,
       turns.id as turn_id,
       coalesce(turns.sender_issuer, '')::text as sender_issuer, coalesce(turns.sender_subject, '')::text as sender_subject
from sessions
join agents on agents.id = sessions.agent_id
join spaces on spaces.id = agents.space_id
left join turns on turns.session_id = sessions.id and turns.ended_at is null and turns.state <> 'queued'
where sessions.id = @session_id;

-- name: StartTurn :one
-- Lock the session before the turn and its predecessors. The stream-only
-- writer has no revision and can only start a turn without a checkpoint.
with parent as (
    select s.id from sessions s join turns t on t.session_id = s.id
    where t.id = @turn_id for no key update of s
)
update turns set started_at = statement_timestamp(), record_revision = record_revision + 1,
       recorded_seq = @through::bigint, last_output_seq = @last_output::bigint,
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
-- already forgotten the turn.
update turns set forgotten_at = now(), forgotten_after = sqlc.narg(request)
where id = @id and forgotten_at is null;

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
               when t.cancel_requested_at is not null and @stop_reason::text in ('', 'cancelled') then 'cancelled'
               when @stop_reason::text <> '' then 'completed'
               else 'failed'
           end as state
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
update turns set ended_at = statement_timestamp(), state = ending.state, control_deadline = null, stop_control_seq = null,
       status_changed_at = greatest(status_changed_at, date_trunc('milliseconds', clock_timestamp())),
       writer_id = null, record_revision = turns.record_revision + 1,
       recorded_seq = @through::bigint, last_output_seq = @last_output::bigint,
       record_digest = sqlc.narg(digest)::bytea,
       replay_through = 0, replay_finished = false, outcome_unknown = @unknown::bool,
       record_incomplete = turns.record_incomplete or @incomplete::bool
           or turns.replay_through > @through::bigint
           or (turns.replay_through > 0 and turns.replay_through = turns.recorded_seq),
       stop_reason = nullif(@stop_reason::text, ''),
       total_tokens = @total_tokens, input_tokens = @input_tokens, output_tokens = @output_tokens,
       thought_tokens = @thought_tokens, cached_read_tokens = @cached_read_tokens, cached_write_tokens = @cached_write_tokens,
       failure_reason = case when ending.keep_failure then turns.failure_reason
                             when ending.state = 'failed' or @unknown::bool then @reason::text end,
       failure_message = case when ending.keep_failure then turns.failure_message
                              when ending.state = 'failed' or @unknown::bool then nullif(@message::text, '') end,
       failure_data = case when ending.keep_failure then turns.failure_data
                           when ending.state = 'failed' or @unknown::bool then sqlc.narg(data)::jsonb::json end,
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
-- A space keeps its atespace until the sandboxes and tags of deleted
-- sessions are gone too.
select (count(*) + (select count(*) from session_cleanup c where c.space_id = @space_id and c.file_id is null))::bigint
from sessions
join agents on agents.id = sessions.agent_id
where agents.space_id = @space_id and (sessions.sandbox is not null or sessions.snapshot is not null);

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
    insert into file_storage (file_id, issuer, subject, bytes, metadata, space_id)
    select id, coalesce(uploader_issuer, ''), coalesce(uploader_subject, ''), size, sqlc.arg(metadata), sqlc.arg(space_id)::uuid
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

-- name: AllocateStorage :one
-- A preview avoids generating WAL on every retry after exhaustion.
-- Only the locked check in the creation transaction admits work.
select aviary_allocate(sqlc.arg(issuer)::text, sqlc.arg(subject)::text,
    sqlc.arg(records)::bigint + coalesce(octet_length(sqlc.narg(message)::jsonb::text), 0), sqlc.arg(files)::bigint,
    sqlc.arg(max_records)::bigint, sqlc.arg(max_files)::bigint, sqlc.arg(action_rate)::bigint, sqlc.arg(byte_rate)::bigint,
    sqlc.arg(preview)::boolean, sqlc.arg(lock_queue)::boolean)::text as refusal;

-- name: ChargeTurn :one
-- Use the bytes actually stored after jsonb normalization.
insert into turn_storage (turn_id, issuer, subject, bytes)
values (sqlc.arg(turn_id), sqlc.arg(issuer), sqlc.arg(subject), sqlc.arg(base)::bigint +
    coalesce((select octet_length(message::text) from turn_messages where turn_id = sqlc.arg(turn_id)), 0))
returning bytes;

-- name: ReleaseFile :exec
delete from file_storage where file_id = sqlc.arg(file_id);

-- name: SizeFork :one
select (select coalesce(sum(s.bytes), 0) from turn_storage s
        join turns t on t.id = s.turn_id where t.session_id = sqlc.arg(session_id))::bigint as records,
       coalesce(sum(f.metadata), 0)::bigint as metadata, coalesce(sum(f.bytes), 0)::bigint as objects
from file_storage f where f.file_id = any(sqlc.arg(files)::uuid[]);

-- name: ReserveFork :exec
insert into fork_storage (id, issuer, subject, bytes, expires_at)
values (sqlc.arg(id), sqlc.arg(issuer), sqlc.arg(subject), sqlc.arg(bytes), clock_timestamp() + make_interval(secs => sqlc.arg(seconds)::float8));

-- name: ReserveCopies :execrows
insert into file_storage (file_id, issuer, subject, bytes, metadata, space_id, fork_id)
select copied.id, sqlc.arg(issuer)::text, sqlc.arg(subject)::text, f.bytes, f.metadata, a.space_id, sqlc.arg(fork_id)::uuid
from unnest(sqlc.arg(from_files)::uuid[]) with ordinality as source(id, n)
join unnest(sqlc.arg(to_files)::uuid[]) with ordinality as copied(id, n) on source.n = copied.n
join file_storage f on f.file_id = source.id
join files on files.id = source.id
join agents a on a.id = files.agent_id
join turns t on t.id = files.turn_id where t.session_id = sqlc.arg(session_id);

-- name: RenewFork :execrows
update fork_storage set expires_at = clock_timestamp() + make_interval(secs => sqlc.arg(seconds)::float8)
where id = sqlc.arg(id) and expires_at > clock_timestamp();

-- name: AdoptFork :execrows
-- This also clears fork_id on the copies. Cleanup cannot claim them
-- after a lost reply to COMMIT.
delete from fork_storage where id = sqlc.arg(id) and expires_at > clock_timestamp();

-- name: CopyTurnStorage :exec
insert into turn_storage (turn_id, issuer, subject, bytes)
select copied.id, sqlc.arg(issuer)::text, sqlc.arg(subject)::text, s.bytes
from unnest(sqlc.arg(from_ids)::uuid[]) with ordinality as source(id, n)
join unnest(sqlc.arg(to_ids)::uuid[]) with ordinality as copied(id, n) on copied.n = source.n
join turn_storage s on s.turn_id = source.id;

-- name: ExpiredForks :many
select id from fork_storage where expires_at <= now() order by expires_at limit 100;

-- name: AbandonFork :exec
-- Both sibling statements see the files before ON DELETE SET NULL.
-- Only the winner of the DELETE may schedule object removal.
with abandoned as (
    delete from fork_storage where fork_storage.id = sqlc.arg(id) and (not sqlc.arg(expired_only)::boolean or expires_at <= now())
    returning id, issuer, subject, bytes
), released as (
    update storage_accounts a set records = a.records - b.bytes from abandoned b
    where a.issuer = b.issuer and a.subject = b.subject
)
insert into session_cleanup (session_id, space_id, file_id)
select b.id, f.space_id, f.file_id from abandoned b join file_storage f on f.fork_id = b.id;
