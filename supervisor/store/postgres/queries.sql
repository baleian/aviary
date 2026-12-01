-- name: CreateProject :one
insert into projects (id, slug, name) values (@id, @slug, @name) returning *;

-- name: GetProject :one
select * from projects where id = @id;

-- name: CreateAgent :one
insert into agents (id, project_id, slug, name, description, harness, instructions, provider_id, model)
select @id::uuid, projects.id, @slug::text, @name::text, @description::text, @harness::text, @instructions::text,
       @provider_id::uuid, @model::text
from projects where projects.id = @project_id
returning *;

-- name: GetAgent :one
select * from agents where id = @id;

-- name: ReplaceAgent :one
-- Returns no row if the agent does not exist or is deleted.
update agents set name = @name, description = @description, instructions = @instructions,
       provider_id = @provider_id, model = @model, updated_at = now()
where id = @id and deleted_at is null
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
update agents set deleted_at = now() where id = @id returning *;

-- name: ListAgents :many
select * from agents where project_id = @project_id and deleted_at is null order by created_at, id;

-- name: CreateSession :one
-- Returns no row if the agent does not exist or is deleted. It takes the key
-- share lock that the insert takes anyway, but before reading the agent, so
-- that an agent being deleted is read as deleted.
insert into sessions (id, agent_id, title, created_by)
select @id::uuid, agents.id, @title::text, sqlc.narg(created_by)::uuid from agents
where agents.id = @agent_id and agents.deleted_at is null
for key share
returning *;

-- name: GetSession :one
select * from sessions where id = @id;

-- name: SetSessionTitle :one
update sessions set title = @title where id = @id returning *;

-- name: SetSandbox :execrows
-- Changes the session's sandbox only if it is still @was. An empty string
-- means none. A sandbox that is set is recorded asleep, since sandboxes are
-- created asleep.
update sessions
set sandbox = nullif(sqlc.arg(sandbox)::text, ''),
    sandbox_state = case when sqlc.arg(sandbox)::text <> '' then 'asleep' end
where id = @id and coalesce(sandbox, '') = sqlc.arg(was)::text;

-- name: SetSandboxState :exec
-- Changes the state only while the session has the sandbox.
update sessions set sandbox_state = sqlc.arg(state)::text
where id = @id and sandbox = sqlc.arg(sandbox)::text;

-- name: UseSandbox :exec
-- Records the use only while the session has the sandbox, and keeps a use
-- that ends later. sandbox_used_at is when the use ends.
update sessions set sandbox_used_at = greatest(sandbox_used_at, now() + make_interval(secs => @seconds::float8))
where id = @id and sandbox = sqlc.arg(sandbox)::text;

-- name: ListSessionsWithSandbox :many
select * from sessions where sandbox is not null;

-- name: CountSandboxes :many
-- Counts the sandboxes of the sessions that have not ended, by state.
select sandbox_state as state, count(*) as sandboxes from sessions
where sandbox is not null and ended_at is null
group by sandbox_state;

-- name: HoldSession :one
-- Keeps the session from being ended until the transaction ends. It takes
-- only the key share lock that adding the turn takes anyway: a stronger lock
-- would block updates of the session, which could deadlock.
select id from sessions where id = @id for key share;

-- name: ListOpenSessions :many
select id from sessions where agent_id = any(@agent_ids::uuid[]) and ended_at is null;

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
-- Lists the agent's sessions with IDs below @before, newest first: IDs
-- increase with creation time.
select * from sessions where agent_id = @agent_id and id < @before order by id desc limit @count;

-- name: ListSessionsOf :many
-- Like ListSessions, for the sessions that one user created.
select * from sessions where agent_id = @agent_id and created_by = @created_by::uuid and id < @before
order by id desc limit @count;

-- name: CreateProvider :one
insert into providers (id, project_id, name, url, headers, api_key, api_key_store_id, api_key_path, api_key_name)
select @id::uuid, projects.id, @name::text, @url::text, sqlc.narg(headers)::jsonb, sqlc.narg(api_key)::bytea,
       sqlc.narg(api_key_store_id)::uuid, @api_key_path::text, @api_key_name::text
from projects where projects.id = @project_id
returning *;

-- name: GetProvider :one
select * from providers where id = @id;

-- name: ListProviders :many
select * from providers where project_id = @project_id order by created_at, id;

-- name: ReplaceProvider :one
update providers set name = @name, url = @url, headers = sqlc.narg(headers), api_key = sqlc.narg(api_key),
       api_key_store_id = sqlc.narg(api_key_store_id), api_key_path = @api_key_path, api_key_name = @api_key_name,
       updated_at = now()
where id = @id
returning *;

-- name: CreateMcpServer :one
insert into mcp_servers (id, project_id, slug, name, url, transport, headers, tools, tools_listed_at)
select @id::uuid, projects.id, @slug::text, @name::text, @url::text, @transport::text, sqlc.narg(headers)::jsonb,
       sqlc.narg(tools)::jsonb, sqlc.narg(tools_listed_at)::timestamptz
from projects where projects.id = @project_id
returning *;

-- name: GetMcpServer :one
select * from mcp_servers where id = @id;

-- name: ListMcpServers :many
select * from mcp_servers where project_id = @project_id order by created_at, id;

-- name: ReplaceMcpServer :one
update mcp_servers set name = @name, url = @url, transport = @transport, headers = sqlc.narg(headers),
       tools = sqlc.narg(tools), tools_listed_at = sqlc.narg(tools_listed_at), updated_at = now()
where id = @id
returning *;

-- name: SetMcpServerTools :execrows
update mcp_servers set tools = @tools::jsonb, tools_listed_at = @tools_listed_at::timestamptz
where id = @id;

-- name: ListAgentMcpServers :many
-- Returns the MCP servers of the agents, in the order of the project's
-- servers.
select agent_mcp_servers.agent_id, agent_mcp_servers.mcp_server_id
from agent_mcp_servers join mcp_servers on mcp_servers.id = agent_mcp_servers.mcp_server_id
where agent_mcp_servers.agent_id = any(@agent_ids::uuid[])
order by mcp_servers.created_at, mcp_servers.id;

-- name: ClearAgentMcpServers :exec
delete from agent_mcp_servers where agent_id = @agent_id;

-- name: AddAgentMcpServer :exec
insert into agent_mcp_servers (agent_id, mcp_server_id) values (@agent_id, @mcp_server_id);

-- name: HoldMcpServer :one
-- Keeps the MCP server from being deleted until the transaction ends.
select id from mcp_servers where id = @id for key share;

-- name: IsAgentMcpServer :one
-- Reports whether the session's agent starts its sessions with the server.
select exists (
    select 1 from sessions join agent_mcp_servers on agent_mcp_servers.agent_id = sessions.agent_id
    where sessions.id = @session_id and agent_mcp_servers.mcp_server_id = @mcp_server_id
)::boolean;

-- name: AddSessionMcpServer :exec
insert into session_mcp_servers (session_id, mcp_server_id, enabled) values (@session_id, @mcp_server_id, @enabled);

-- name: ClearSessionMcpServer :exec
delete from session_mcp_servers where session_id = @session_id and mcp_server_id = @mcp_server_id;

-- name: ClearSessionMcpServers :exec
delete from session_mcp_servers where session_id = @session_id;

-- name: ListSessionMcpServers :many
-- Returns, for each session that has not ended, the MCP servers of its next
-- turns: the agent's servers with what the session turned on or off, in the
-- order of the project's servers.
select sessions.id as session_id, mcp_servers.id as mcp_server_id
from sessions
join agents on agents.id = sessions.agent_id
join mcp_servers on mcp_servers.project_id = agents.project_id
left join session_mcp_servers chosen on chosen.session_id = sessions.id and chosen.mcp_server_id = mcp_servers.id
left join agent_mcp_servers bound on bound.agent_id = sessions.agent_id and bound.mcp_server_id = mcp_servers.id
where sessions.id = any(@session_ids::uuid[]) and sessions.ended_at is null
  and coalesce(chosen.enabled, bound.agent_id is not null)
order by mcp_servers.created_at, mcp_servers.id;

-- name: DeleteMcpServer :execrows
delete from mcp_servers where id = @id;

-- name: CreateSecretStore :one
insert into secret_stores (id, project_id, name, kind, settings, credential)
select @id::uuid, projects.id, @name::text, @kind::text, @settings::jsonb, @credential::bytea
from projects where projects.id = @project_id
returning *;

-- name: GetSecretStore :one
select * from secret_stores where id = @id;

-- name: ListSecretStores :many
select * from secret_stores where project_id = @project_id order by created_at, id;

-- name: ReplaceSecretStore :one
update secret_stores
set name = @name, kind = @kind, settings = @settings, credential = @credential, updated_at = now()
where id = @id
returning *;

-- name: StartTurn :one
-- Records that the harness is ready for the message, and returns the seconds
-- since dispatch. It returns no row if the turn had already started.
update turns set started_at = now()
where id = @turn_id and started_at is null
returning coalesce(extract(epoch from now() - dispatched_at), 0)::float8 as startup;

-- name: Lock :exec
-- Waits for the advisory lock with the key and holds it until the
-- transaction ends.
select pg_advisory_xact_lock(@key);

-- name: CreateTurn :one
-- Returns no row if the session does not exist or has ended.
insert into turns (id, session_id, seq, state, text, created_by, action, message_id, shows_surfaces, links)
select @id::uuid, sessions.id,
       (select coalesce(max(seq), 0) + 1 from turns where session_id = sessions.id),
       'queued', @text::text, sqlc.narg(created_by)::uuid, sqlc.narg(action)::jsonb, sqlc.narg(message_id)::text,
       @shows_surfaces::boolean, sqlc.narg(links)::jsonb
from sessions where sessions.id = @session_id and sessions.ended_at is null
returning *;

-- name: GetTurn :one
select * from turns where id = @id;

-- name: ExpectAttachments :one
-- Returns no row if the session does not exist or has ended.
update sessions set has_attachments = true where id = @id and ended_at is null returning id;

-- name: CreateAttachment :one
-- Returns no row if the session does not exist or has ended.
insert into attachments (id, session_id, name, media_type, size, created_by)
select @id::uuid, sessions.id, @name::text, @media_type::text, @size::bigint, sqlc.narg(created_by)::uuid
from sessions where sessions.id = @session_id and sessions.ended_at is null
returning *;

-- name: GetAttachment :one
select * from attachments where id = @id;

-- name: ListTurnAttachments :many
select * from attachments where turn_id = any(@turn_ids::uuid[]) order by turn_id, position;

-- name: LockUnsentAttachments :many
-- Locks the given attachments that are the session's and that no message
-- carries, until the transaction ends.
select * from attachments
where id = any(@ids::uuid[]) and session_id = @session_id and turn_id is null
for update;

-- name: AttachToTurn :exec
update attachments set turn_id = @turn_id, position = @position, name = @name where id = @id;

-- name: ListUnsentAttachments :many
select * from attachments where turn_id is null and created_at < @before order by created_at limit @count;

-- name: DeleteUnsentAttachment :execrows
delete from attachments where id = @id and turn_id is null;

-- name: ListLeftAttachments :many
-- Lists the sessions that ended before @before and may have left attachments
-- in the object storage.
select id from sessions
where has_attachments and ended_at is not null and ended_at < @before
order by ended_at limit @count;

-- name: ForgetAttachments :exec
update sessions set has_attachments = false where id = @id and ended_at is not null;

-- name: ListTurns :many
select * from turns where session_id = @session_id and seq < @before order by seq desc limit @count;

-- name: ListLastTurns :many
-- Lists the newest turn of each of the sessions that has one.
select distinct on (session_id) * from turns where session_id = any(@session_ids::uuid[]) order by session_id, seq desc;

-- name: GetTurnHarness :one
select agents.harness
from turns
join sessions on sessions.id = turns.session_id
join agents on agents.id = sessions.agent_id
where turns.id = @id;

-- name: CountQueuedTurns :one
select count(*) from turns where state = 'queued';

-- name: QueuedTurns :many
select id from turns where state = 'queued' order by created_at, id;

-- name: NextTurns :many
-- Lists the oldest queued turns, with their sessions' sandboxes.
select turns.id as turn_id, turns.session_id, agents.harness, coalesce(sessions.sandbox, '') as sandbox,
       coalesce(sessions.sandbox_state, '') as sandbox_state,
       extract(epoch from now() - turns.created_at)::float8 as waited
from turns
join sessions on sessions.id = turns.session_id
join agents on agents.id = sessions.agent_id
where turns.state = 'queued'
order by turns.created_at, turns.id
limit @max;

-- name: IdleSandboxes :many
-- Lists the sessions whose sandboxes are recorded awake and idle, as
-- store.Store.IdleSandboxes describes, the longest idle first; idle is in
-- seconds. A session's unfinished turn is its last.
select sessions.id, coalesce(sessions.sandbox, '') as sandbox,
       extract(epoch from now() - greatest(coalesce(last.ended_at, asked.at, sessions.created_at),
                                           sessions.sandbox_used_at))::float8 as idle
from sessions
left join lateral (select turns.id, turns.ended_at, turns.cancel_requested_at from turns
                   where turns.session_id = sessions.id order by turns.seq desc limit 1) as last on true
left join lateral (select min(approvals.requested_at) as at from approvals
                   where last.ended_at is null and last.cancel_requested_at is null
                     and approvals.turn_id = last.id and approvals.answered_at is null
                     and approvals.resolved_at is null) as asked on true
where sessions.sandbox is not null and sessions.sandbox_state = 'awake'
  and (sessions.sandbox_used_at is null or sessions.sandbox_used_at <= now())
  and (last.id is null or last.ended_at is not null or asked.at is not null)
order by idle desc, sessions.id
limit @max;

-- name: DispatchTurn :execrows
-- Dispatches the turn if it is still queued: it may have been cancelled since
-- it was read.
update turns set state = 'dispatching', dispatched_at = now()
where id = @id and state = 'queued';

-- name: DispatchedTurns :many
select id, coalesce(extract(epoch from now() - cancel_requested_at), 0)::float8 as cancelling
from turns where ended_at is null and state in ('dispatching', 'running');

-- name: ListUnfinishedTurns :many
-- Lists the turns that have not ended. age is the seconds since the turn left
-- the queue or, for a queued turn, since its message. asking is the number of
-- its requests that wait for a person.
select agents.harness, turns.state, (turns.started_at is not null)::boolean as started,
       extract(epoch from now() - coalesce(turns.dispatched_at, turns.created_at))::float8 as age,
       (select count(*) from approvals
        where approvals.turn_id = turns.id and approvals.answered_at is null and approvals.resolved_at is null) as asking
from turns
join sessions on sessions.id = turns.session_id
join agents on agents.id = sessions.agent_id
where turns.ended_at is null;

-- name: FollowTurn :execrows
update turns set state = 'running' where id = @id and state in ('dispatching', 'running');

-- name: FollowedTurn :one
select sqlc.embed(turns), agents.id as agent_id, agents.project_id, agents.harness, agents.instructions,
       providers.url as provider_url, agents.model, sessions.sandbox, sessions.sandbox_state,
       extract(epoch from now() - coalesce(turns.dispatched_at, turns.created_at))::float8 as dispatched
from turns
join sessions on sessions.id = turns.session_id
join agents on agents.id = sessions.agent_id
join providers on providers.id = agents.provider_id
where turns.id = @id;

-- name: SessionTurn :one
-- Returns the origin of the session's running turn, with the current
-- provider of its agent and the secret store of the provider's key.
select turns.id as turn_id, sessions.id as session_id, agents.id as agent_id, agents.project_id, turns.created_by,
       coalesce(users.subject, '')::text as subject, coalesce(users.username, '')::text as username,
       agents.provider_id, providers.url as provider_url, providers.headers as provider_headers,
       providers.api_key as provider_api_key,
       providers.api_key_store_id, providers.api_key_path, providers.api_key_name,
       coalesce(secret_stores.name, '')::text as store_name, coalesce(secret_stores.kind, '')::text as store_kind,
       secret_stores.settings as store_settings, secret_stores.credential as store_credential,
       secret_stores.created_at as store_created_at, secret_stores.updated_at as store_updated_at
from turns
join sessions on sessions.id = turns.session_id
join agents on agents.id = sessions.agent_id
join providers on providers.id = agents.provider_id
left join users on users.id = turns.created_by
left join secret_stores on secret_stores.id = providers.api_key_store_id
where turns.session_id = @session_id and turns.state = 'running';

-- name: LastTurn :one
-- Returns the origin of the session's dispatched turn with the highest
-- number; the unique key on (session_id, seq) serves the order.
select turns.id as turn_id, sessions.id as session_id, agents.id as agent_id, agents.project_id, turns.created_by,
       coalesce(users.subject, '')::text as subject, coalesce(users.username, '')::text as username
from turns
join sessions on sessions.id = turns.session_id
join agents on agents.id = sessions.agent_id
left join users on users.id = turns.created_by
where turns.session_id = @session_id and turns.dispatched_at is not null
order by turns.seq desc
limit 1;

-- name: SetFinished :exec
update turns set stop_reason = @stop_reason::text, total_tokens = @total_tokens, input_tokens = @input_tokens,
       output_tokens = @output_tokens, thought_tokens = @thought_tokens,
       cached_read_tokens = @cached_read_tokens, cached_write_tokens = @cached_write_tokens
where id = @id;

-- name: CancelTurn :one
-- Ends a queued turn at once, and only requests cancellation of a dispatched
-- one.
update turns set
       state = case when state = 'queued' then 'cancelled' else state end,
       ended_at = case when state = 'queued' then now() end,
       cancel_requested_at = coalesce(cancel_requested_at, now())
where id = @id and ended_at is null
returning *;

-- name: ExpireTurns :many
update turns set state = 'expired', ended_at = now()
where state = 'queued' and created_at < now() - make_interval(secs => @seconds::float8)
returning *;

-- name: EndTurn :one
-- Ends the turn as cancelled, completed or failed, as store.Store.EndTurn
-- describes.
with ending as (
    select case
               when cancel_requested_at is not null
                    and not (@succeeded::boolean and coalesce(stop_reason, 'cancelled') <> 'cancelled') then 'cancelled'
               when @succeeded::boolean and stop_reason is not null then 'completed'
               else 'failed'
           end as state
    from turns where id = @id and ended_at is null
)
update turns set ended_at = now(), state = ending.state,
       failure_reason = case when ending.state = 'failed' then @reason::text end,
       failure_message = case when ending.state = 'failed' then nullif(@message::text, '') end
from ending
where turns.id = @id and turns.ended_at is null
returning turns.*;

-- name: AddTurnItems :copyfrom
insert into turn_items (turn_id, seq, item) values (@turn_id, @seq, @item);

-- name: ListTurnItems :many
select turn_id, item from turn_items where turn_id = any(@turn_ids::uuid[]) order by turn_id, seq;

-- name: AddApproval :exec
-- Does nothing if the request exists, since a runner may report a request
-- again.
insert into approvals (turn_id, id, kind, request) values (@turn_id, @id, @kind, @request)
on conflict (turn_id, id) do nothing;

-- name: ResolveApproval :one
-- Records the request's outcome, and returns the request and the seconds it
-- waited. It returns no row if the request was already resolved.
update approvals set outcome = @outcome, resolved_at = now()
where turn_id = @turn_id and id = @id and resolved_at is null
returning request, extract(epoch from now() - requested_at)::float8 as waited;

-- name: GetApproval :one
select * from approvals where turn_id = @turn_id and id = @id;

-- name: AnswerApproval :execrows
-- Records the chosen option, unless the request has an answer already or is
-- resolved, or its turn has ended.
update approvals set option_id = @option_id::text, answered_at = now(), answered_by = sqlc.narg(answered_by)
from turns
where approvals.turn_id = @turn_id and approvals.id = @id
  and approvals.answered_at is null and approvals.resolved_at is null
  and turns.id = approvals.turn_id and turns.ended_at is null;

-- name: LastSurfaceCall :one
-- Returns the turn's last call that waited on the surface.
select id from approvals
where turn_id = @turn_id and kind = 'surface' and request->>'id' = @surface::text
order by requested_at desc limit 1;

-- name: AnswerSurface :execrows
-- Records what a person said, unless the call has an answer already or is
-- resolved, or its turn has ended.
update approvals set answer = @answer, answered_at = now(), answered_by = sqlc.narg(answered_by)
from turns
where approvals.turn_id = @turn_id and approvals.id = @id
  and approvals.answered_at is null and approvals.resolved_at is null
  and turns.id = approvals.turn_id and turns.ended_at is null;

-- name: WaitingApprovals :many
select request from approvals
where turn_id = @turn_id and kind = 'approval' and answered_at is null and resolved_at is null
order by requested_at, id;

-- name: WaitingRequests :many
select id, kind, request, requested_at from approvals
where turn_id = @turn_id and answered_at is null and resolved_at is null
order by requested_at, id;

-- name: WaitingSurfaces :many
select (request->>'id')::text as surface from approvals
where turn_id = @turn_id and kind = 'surface' and answered_at is null and resolved_at is null
order by requested_at, id;

-- name: WaitedForAnswers :one
-- The seconds during which at least one of the turn's requests waited for an
-- answer, until now if one waits. A request resolved without an answer
-- waited until it was resolved. Each request adds the time that it waited
-- after those made before it.
with waits as (
    select id, requested_at, coalesce(answered_at, resolved_at, now()) as waited_until
    from approvals where turn_id = @turn_id
), added as (
    select waited_until, greatest(requested_at, coalesce(max(waited_until) over (
        order by requested_at, id rows between unbounded preceding and 1 preceding), requested_at)) as since
    from waits
)
select coalesce(sum(extract(epoch from waited_until - since)), 0)::float8 as waited
from added where waited_until > since;

-- name: Answers :many
-- Lists the answers not yet delivered to the harnesses of unfinished turns:
-- those of the turn, or of all turns if turn_id is null.
select approvals.turn_id, approvals.id, approvals.kind, coalesce(approvals.option_id, '')::text as option_id, approvals.answer
from approvals
join turns on turns.id = approvals.turn_id
where approvals.answered_at is not null and approvals.resolved_at is null and turns.ended_at is null
  and (sqlc.narg(turn_id)::uuid is null or approvals.turn_id = sqlc.narg(turn_id));

-- name: GetUserBySubject :one
select * from users where subject = @subject;

-- name: FreeUsername :exec
-- Takes the username from any other user, since the provider has given it to
-- the user with the subject.
update users set username = null where username = @username::text and subject <> @subject::text;

-- name: SeeUser :one
-- Creates the user with the subject, or updates it if it exists. A null
-- username keeps the current one.
insert into users (id, subject, username, display_name)
values (@id, @subject, sqlc.narg(username), @display_name)
on conflict (subject) do update
set username = coalesce(excluded.username, users.username), display_name = excluded.display_name
returning *;

-- name: ListRoles :many
select * from roles order by name;

-- name: SetRole :one
update roles set permissions = @permissions, updated_at = now(), updated_by = sqlc.narg(updated_by)
where name = @name
returning *;

-- name: IsMember :one
-- Reports whether the user who has the username is a member of the project.
select exists (
    select 1 from project_members
    join users on users.id = project_members.user_id
    where project_members.project_id = @project_id and users.username = @username::text
);

-- name: AddMember :one
insert into project_members (id, project_id, username, group_name, role, permissions, updated_by)
select @id::uuid, projects.id, sqlc.narg(username)::text, sqlc.narg(group_name)::text,
       sqlc.narg(role)::text, sqlc.narg(permissions)::text[], sqlc.narg(updated_by)::uuid
from projects where projects.id = @project_id
returning id;

-- name: DropMembersBeforeClaim :exec
-- Deletes the membership of the user who has the username in each project
-- that awaits a member under it, so that the awaited member takes its place.
delete from project_members as member
using project_members as awaited, users
where awaited.project_id = member.project_id and awaited.username = @username::text
  and users.id = member.user_id and users.username = @username::text;

-- name: ClaimMembers :exec
-- Gives the members awaited under the username to the user who has it.
update project_members set user_id = users.id, username = null
from users
where project_members.username = @username::text and users.username = @username::text;

-- name: SetMember :execrows
update project_members
set role = sqlc.narg(role), permissions = sqlc.narg(permissions)::text[], updated_at = now(), updated_by = sqlc.narg(updated_by)
where id = @id;

-- name: RemoveMember :execrows
delete from project_members where id = @id;

-- name: GetMember :one
select project_members.*, users.subject, users.username as user_username, users.display_name, users.created_at as user_created_at
from project_members left join users on users.id = project_members.user_id
where project_members.id = @id;

-- name: ListMembers :many
select project_members.*, users.subject, users.username as user_username, users.display_name, users.created_at as user_created_at
from project_members left join users on users.id = project_members.user_id
where project_members.project_id = @project_id
order by project_members.created_at, project_members.id;

-- name: ListProjects :many
select * from projects order by created_at, id;

-- name: ListProjectsOfMember :many
select projects.* from projects
where exists (
    select 1 from project_members
    where project_members.project_id = projects.id
      and (project_members.user_id = sqlc.narg(user_id)::uuid or project_members.group_name = any(@groups::text[]))
)
order by projects.created_at, projects.id;

-- name: ListPermissions :many
-- Returns, for each member of the project that is the user or one of the
-- groups, its own permissions or its role's.
select coalesce(project_members.permissions, roles.permissions)::text[] as permissions
from project_members left join roles on roles.name = project_members.role
where project_members.project_id = @project_id
  and (project_members.user_id = sqlc.narg(user_id)::uuid or project_members.group_name = any(@groups::text[]));
