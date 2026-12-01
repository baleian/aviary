-- name: CreateProject :exec
insert into projects (id, slug, name) values (sqlc.arg(id), sqlc.arg(slug), sqlc.arg(name));

-- name: GetProject :one
select * from projects where id = ?;

-- name: CreateAgent :execrows
insert into agents (id, project_id, slug, name, description, harness, instructions, provider_id, model)
select sqlc.arg(id), projects.id, sqlc.arg(slug), sqlc.arg(name), sqlc.arg(description), sqlc.arg(harness),
       sqlc.arg(instructions), sqlc.arg(provider_id), sqlc.arg(model)
from projects where projects.id = sqlc.arg(project_id);

-- name: GetAgent :one
select * from agents where id = ?;

-- name: ReplaceAgent :execrows
-- Changes nothing if the agent does not exist or is deleted.
update agents set name = sqlc.arg(name), description = sqlc.arg(description), instructions = sqlc.arg(instructions),
       provider_id = sqlc.arg(provider_id), model = sqlc.arg(model), updated_at = now(6)
where id = sqlc.arg(id) and deleted_at is null;

-- name: LockAgent :one
-- Locks the agent until the transaction ends, so that it gets no session
-- meanwhile.
select * from agents where id = ? for update;

-- name: HoldAgent :one
-- Keeps the agent from being deleted until the transaction ends. Returns no
-- row if the agent does not exist or is deleted.
select id from agents where id = ? and deleted_at is null for share;

-- name: LockAgentSessions :many
-- Locks the agent's sessions that have not ended until the transaction ends,
-- so that none of them accepts a message meanwhile.
select id from sessions where agent_id = ? and ended_at is null for update;

-- name: IsAgentBusy :one
-- Reports whether a session of the agent has an unfinished turn.
select exists (select 1 from turns join sessions on sessions.id = turns.session_id
               where sessions.agent_id = ? and turns.ended_at is null);

-- name: EndAgentSessions :exec
update sessions set ended_at = now(6), end_reason = 'agent_deleted' where agent_id = ? and ended_at is null;

-- name: ListSessionsEndedWithAgent :many
select * from sessions where agent_id = ? and end_reason = 'agent_deleted';

-- name: DeleteAgent :exec
update agents set deleted_at = now(6) where id = ?;

-- name: ListAgents :many
select * from agents where project_id = ? and deleted_at is null order by created_at, id;

-- name: CreateSession :execrows
insert into sessions (id, agent_id, title, created_by)
select sqlc.arg(id), agents.id, sqlc.arg(title), sqlc.narg(created_by) from agents where agents.id = sqlc.arg(agent_id);

-- name: GetSession :one
select * from sessions where id = ?;

-- name: SetSessionTitle :execrows
update sessions set title = sqlc.arg(title) where id = sqlc.arg(id);

-- name: SetSandbox :exec
-- A sandbox that is set is recorded asleep, since sandboxes are created
-- asleep.
update sessions
set sandbox_state = if(sqlc.narg(sandbox) is null, null, 'asleep'),
    sandbox = sqlc.narg(sandbox)
where id = sqlc.arg(id);

-- name: SetSandboxState :exec
-- Changes the state only while the session has the sandbox.
update sessions set sandbox_state = sqlc.arg(state)
where id = sqlc.arg(id) and sandbox = sqlc.arg(sandbox);

-- name: UseSandbox :exec
-- Records the use only while the session has the sandbox, and keeps a use
-- that ends later. sandbox_used_at is when the use ends.
update sessions
set sandbox_used_at = greatest(coalesce(sandbox_used_at, now(6)), now(6) + interval sqlc.arg(microseconds) microsecond)
where id = sqlc.arg(id) and sandbox = sqlc.arg(sandbox);

-- name: ListSessionsWithSandbox :many
select * from sessions where sandbox is not null;

-- name: CountSandboxes :many
-- Counts the sandboxes of the sessions that have not ended, by state.
select sandbox_state as state, count(*) as sandboxes from sessions
where sandbox is not null and ended_at is null
group by sandbox_state;

-- name: ListSessions :many
-- Lists the agent's sessions with IDs below before, newest first: IDs
-- increase with creation time.
select * from sessions where agent_id = sqlc.arg(agent_id) and id < sqlc.arg(before) order by id desc limit ?;

-- name: ListSessionsOf :many
-- Like ListSessions, for the sessions that one user created.
select * from sessions
where agent_id = sqlc.arg(agent_id) and created_by = sqlc.arg(created_by) and id < sqlc.arg(before)
order by id desc limit ?;

-- name: ListOpenSessions :many
select id from sessions where agent_id in (sqlc.slice('agent_ids')) and ended_at is null;

-- name: LockSession :one
-- Locks the session until the transaction ends, which serializes accepting
-- its messages and ending it.
select * from sessions where id = ? for update;

-- name: IsSessionBusy :one
-- Reports whether the session has an unfinished turn.
select exists (select 1 from turns where session_id = ? and ended_at is null);

-- name: EndSession :exec
update sessions set ended_at = now(6), end_reason = sqlc.narg(reason) where id = sqlc.arg(id);

-- name: CreateProvider :execrows
insert into providers (id, project_id, name, url, headers, api_key, api_key_store_id, api_key_path, api_key_name)
select sqlc.arg(id), projects.id, sqlc.arg(name), sqlc.arg(url), sqlc.narg(headers), sqlc.narg(api_key),
       sqlc.narg(api_key_store_id), sqlc.arg(api_key_path), sqlc.arg(api_key_name)
from projects where projects.id = sqlc.arg(project_id);

-- name: GetProvider :one
select * from providers where id = ?;

-- name: ListProviders :many
select * from providers where project_id = ? order by created_at, id;

-- name: ReplaceProvider :execrows
update providers set name = sqlc.arg(name), url = sqlc.arg(url), headers = sqlc.narg(headers),
       api_key = sqlc.narg(api_key),
       api_key_store_id = sqlc.narg(api_key_store_id), api_key_path = sqlc.arg(api_key_path),
       api_key_name = sqlc.arg(api_key_name), updated_at = now(6)
where id = sqlc.arg(id);

-- name: CreateMcpServer :execrows
insert into mcp_servers (id, project_id, slug, name, url, transport, headers, tools, tools_listed_at)
select sqlc.arg(id), projects.id, sqlc.arg(slug), sqlc.arg(name), sqlc.arg(url), sqlc.arg(transport), sqlc.narg(headers),
       sqlc.narg(tools), sqlc.narg(tools_listed_at)
from projects where projects.id = sqlc.arg(project_id);

-- name: GetMcpServer :one
select * from mcp_servers where id = ?;

-- name: ListMcpServers :many
select * from mcp_servers where project_id = ? order by created_at, id;

-- name: ReplaceMcpServer :execrows
update mcp_servers set name = sqlc.arg(name), url = sqlc.arg(url), transport = sqlc.arg(transport),
       headers = sqlc.narg(headers), tools = sqlc.narg(tools), tools_listed_at = sqlc.narg(tools_listed_at),
       updated_at = now(6)
where id = sqlc.arg(id);

-- name: SetMcpServerTools :execrows
update mcp_servers set tools = sqlc.arg(tools), tools_listed_at = sqlc.arg(tools_listed_at)
where id = sqlc.arg(id);

-- name: ListAgentMcpServers :many
-- Returns the MCP servers of the agents, in the order of the project's
-- servers.
select agent_mcp_servers.agent_id, agent_mcp_servers.mcp_server_id
from agent_mcp_servers join mcp_servers on mcp_servers.id = agent_mcp_servers.mcp_server_id
where agent_mcp_servers.agent_id in (sqlc.slice('agent_ids'))
order by mcp_servers.created_at, mcp_servers.id;

-- name: ClearAgentMcpServers :exec
delete from agent_mcp_servers where agent_id = ?;

-- name: AddAgentMcpServer :exec
insert into agent_mcp_servers (agent_id, mcp_server_id) values (?, ?);

-- name: HoldMcpServer :one
-- Keeps the MCP server from being deleted until the transaction ends.
select id from mcp_servers where id = ? for share;

-- name: IsAgentMcpServer :one
-- Reports whether the session's agent starts its sessions with the server.
select exists (
    select 1 from sessions join agent_mcp_servers on agent_mcp_servers.agent_id = sessions.agent_id
    where sessions.id = sqlc.arg(session_id) and agent_mcp_servers.mcp_server_id = sqlc.arg(mcp_server_id)
);

-- name: AddSessionMcpServer :exec
insert into session_mcp_servers (session_id, mcp_server_id, enabled) values (?, ?, ?);

-- name: ClearSessionMcpServer :exec
delete from session_mcp_servers where session_id = ? and mcp_server_id = ?;

-- name: ClearSessionMcpServers :exec
delete from session_mcp_servers where session_id = ?;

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
where sessions.id in (sqlc.slice('session_ids')) and sessions.ended_at is null
  and coalesce(chosen.enabled, bound.agent_id is not null)
order by mcp_servers.created_at, mcp_servers.id;

-- name: DeleteMcpServer :execrows
delete from mcp_servers where id = ?;

-- name: CreateSecretStore :execrows
insert into secret_stores (id, project_id, name, kind, settings, credential)
select sqlc.arg(id), projects.id, sqlc.arg(name), sqlc.arg(kind), sqlc.arg(settings), sqlc.arg(credential)
from projects where projects.id = sqlc.arg(project_id);

-- name: GetSecretStore :one
select * from secret_stores where id = ?;

-- name: ListSecretStores :many
select * from secret_stores where project_id = ? order by created_at, id;

-- name: ReplaceSecretStore :execrows
update secret_stores
set name = sqlc.arg(name), kind = sqlc.arg(kind), settings = sqlc.arg(settings), credential = sqlc.arg(credential),
    updated_at = now(6)
where id = sqlc.arg(id);

-- name: Lock :one
-- Waits for the lock with the name and holds it until the transaction ends.
select name from locks where name = ? for update;

-- name: NextSeq :one
select cast(coalesce(max(seq), 0) + 1 as signed) as seq from turns where session_id = ?;

-- name: CreateTurn :exec
insert into turns (id, session_id, seq, state, text, created_by, action, message_id, shows_surfaces, links)
values (sqlc.arg(id), sqlc.arg(session_id), sqlc.arg(seq), 'queued', sqlc.arg(text), sqlc.narg(created_by), sqlc.narg(action), sqlc.narg(message_id), sqlc.arg(shows_surfaces), sqlc.narg(links));

-- name: GetTurn :one
select * from turns where id = ?;

-- name: ExpectAttachments :exec
update sessions set has_attachments = true where id = ?;

-- name: CreateAttachment :exec
insert into attachments (id, session_id, name, media_type, size, created_by)
values (sqlc.arg(id), sqlc.arg(session_id), sqlc.arg(name), sqlc.arg(media_type), sqlc.arg(size), sqlc.narg(created_by));

-- name: GetAttachment :one
select * from attachments where id = ?;

-- name: ListTurnAttachments :many
select * from attachments where turn_id in (sqlc.slice('turn_ids')) order by turn_id, position;

-- name: LockUnsentAttachments :many
-- Locks the given attachments that are the session's and that no message
-- carries, until the transaction ends.
select * from attachments
where id in (sqlc.slice('ids')) and session_id = sqlc.arg(session_id) and turn_id is null
for update;

-- name: AttachToTurn :exec
update attachments set turn_id = sqlc.arg(turn_id), position = sqlc.arg(position), name = sqlc.arg(name) where id = sqlc.arg(id);

-- name: ListUnsentAttachments :many
select * from attachments where turn_id is null and created_at < sqlc.arg(before) order by created_at limit ?;

-- name: DeleteUnsentAttachment :execrows
delete from attachments where id = ? and turn_id is null;

-- name: ListLeftAttachments :many
-- Lists the sessions that ended before the given time and may have left
-- attachments in the object storage.
select id from sessions
where has_attachments = true and ended_at < sqlc.arg(before)
order by ended_at limit ?;

-- name: ForgetAttachments :exec
update sessions set has_attachments = false where id = ? and ended_at is not null;

-- name: LockTurn :one
-- Locks the turn until the transaction ends, which serializes changes to it.
select * from turns where id = ? for update;

-- name: ListTurns :many
select * from turns where session_id = sqlc.arg(session_id) and seq < sqlc.arg(before) order by seq desc limit ?;

-- name: ListLastTurns :many
-- Lists the newest turn of each of the sessions that has one.
select turns.* from turns
join (
    select other.session_id, max(other.seq) as seq from turns as other
    where other.session_id in (sqlc.slice('session_ids')) group by other.session_id
) as newest on newest.session_id = turns.session_id and newest.seq = turns.seq;

-- name: GetTurnHarness :one
select agents.harness
from turns
join sessions on sessions.id = turns.session_id
join agents on agents.id = sessions.agent_id
where turns.id = ?;

-- name: CountQueuedTurns :one
select count(*) from turns where state = 'queued';

-- name: QueuedTurns :many
select id from turns where state = 'queued' order by created_at, id;

-- name: NextTurns :many
-- Lists the oldest queued turns, with their sessions' sandboxes.
select turns.id as turn_id, turns.session_id, agents.harness, coalesce(sessions.sandbox, '') as sandbox,
       coalesce(sessions.sandbox_state, '') as sandbox_state,
       cast(timestampdiff(microsecond, turns.created_at, now(6)) as signed) as waited
from turns
join sessions on sessions.id = turns.session_id
join agents on agents.id = sessions.agent_id
where turns.state = 'queued'
order by turns.created_at, turns.id
limit ?;

-- name: IdleSandboxes :many
-- Lists the sessions whose sandboxes are recorded awake and idle, as
-- store.Store.IdleSandboxes describes, the longest idle first; idle is in
-- microseconds.
select sessions.id, coalesce(sessions.sandbox, '') as sandbox,
       cast(timestampdiff(microsecond,
                          greatest(coalesce((select last.ended_at from turns as last
                                             where last.session_id = sessions.id order by last.seq desc limit 1),
                                            (select min(approvals.requested_at) from turns
                                             join approvals on approvals.turn_id = turns.id
                                             where turns.session_id = sessions.id and turns.state = 'running'
                                               and approvals.answered_at is null and approvals.resolved_at is null),
                                            sessions.created_at),
                                   -- Never later than the other, if it was never used.
                                   coalesce(sessions.sandbox_used_at, sessions.created_at)),
                          now(6)) as signed) as idle
from sessions
where sessions.sandbox is not null and sessions.sandbox_state = 'awake'
  and (sessions.sandbox_used_at is null or sessions.sandbox_used_at <= now(6))
  and (not exists (select 1 from turns
                   where turns.session_id = sessions.id and turns.state in ('queued', 'dispatching', 'running'))
       or exists (select 1 from turns
                  join approvals on approvals.turn_id = turns.id
                  where turns.session_id = sessions.id and turns.state = 'running'
                    and turns.cancel_requested_at is null
                    and approvals.answered_at is null and approvals.resolved_at is null))
order by idle desc, sessions.id
limit ?;

-- name: DispatchTurn :execrows
-- Dispatches the turn if it is still queued: it may have been cancelled since
-- it was read.
update turns set state = 'dispatching', dispatched_at = now(6) where id = ? and state = 'queued';

-- name: DispatchedTurns :many
select id, cast(coalesce(timestampdiff(microsecond, cancel_requested_at, now(6)), 0) as signed) as cancelling
from turns where state in ('dispatching', 'running');

-- name: ListUnfinishedTurns :many
-- Lists the turns that have not ended, which are found by their state. age is
-- the microseconds since the turn left the queue or, for a queued turn, since
-- its message. asking is the number of its requests that wait for a person.
select agents.harness, turns.state, turns.started_at is not null as started,
       cast(timestampdiff(microsecond, coalesce(turns.dispatched_at, turns.created_at), now(6)) as signed) as age,
       (select count(*) from approvals
        where approvals.turn_id = turns.id and approvals.answered_at is null and approvals.resolved_at is null) as asking
from turns
join sessions on sessions.id = turns.session_id
join agents on agents.id = sessions.agent_id
where turns.state in ('queued', 'dispatching', 'running');

-- name: FollowTurn :exec
update turns set state = 'running' where id = ? and state in ('dispatching', 'running');

-- name: FollowedTurn :one
select sqlc.embed(turns), agents.id as agent_id, agents.project_id, agents.harness, agents.instructions,
       providers.url as provider_url, agents.model, sessions.sandbox, sessions.sandbox_state,
       cast(timestampdiff(microsecond, coalesce(turns.dispatched_at, turns.created_at), now(6)) as signed) as dispatched
from turns
join sessions on sessions.id = turns.session_id
join agents on agents.id = sessions.agent_id
join providers on providers.id = agents.provider_id
where turns.id = ?;

-- name: SessionTurn :one
-- Returns the origin of the session's running turn, with the current
-- provider of its agent and the secret store of the provider's key.
select turns.id as turn_id, sessions.id as session_id, agents.id as agent_id, agents.project_id, turns.created_by,
       coalesce(users.subject, '') as subject, coalesce(users.username, '') as username,
       agents.provider_id, providers.url as provider_url, providers.headers as provider_headers,
       providers.api_key as provider_api_key,
       providers.api_key_store_id, providers.api_key_path, providers.api_key_name,
       coalesce(secret_stores.name, '') as store_name, coalesce(secret_stores.kind, '') as store_kind,
       secret_stores.settings as store_settings, secret_stores.credential as store_credential,
       secret_stores.created_at as store_created_at, secret_stores.updated_at as store_updated_at
from turns
join sessions on sessions.id = turns.session_id
join agents on agents.id = sessions.agent_id
join providers on providers.id = agents.provider_id
left join users on users.id = turns.created_by
left join secret_stores on secret_stores.id = providers.api_key_store_id
where turns.session_id = ? and turns.state = 'running';

-- name: LastTurn :one
-- Returns the origin of the session's dispatched turn with the highest
-- number; the unique key on (session_id, seq) serves the order.
select turns.id as turn_id, sessions.id as session_id, agents.id as agent_id, agents.project_id, turns.created_by,
       coalesce(users.subject, '') as subject, coalesce(users.username, '') as username
from turns
join sessions on sessions.id = turns.session_id
join agents on agents.id = sessions.agent_id
left join users on users.id = turns.created_by
where turns.session_id = ? and turns.dispatched_at is not null
order by turns.seq desc
limit 1;

-- name: StartTurn :exec
update turns set started_at = now(6) where id = ?;

-- name: Startup :one
-- Returns the microseconds from the turn's dispatch to its start.
select cast(coalesce(timestampdiff(microsecond, dispatched_at, started_at), 0) as signed) as startup from turns where id = ?;

-- name: SetFinished :exec
update turns set stop_reason = sqlc.arg(stop_reason), total_tokens = sqlc.narg(total_tokens),
       input_tokens = sqlc.narg(input_tokens), output_tokens = sqlc.narg(output_tokens),
       thought_tokens = sqlc.narg(thought_tokens), cached_read_tokens = sqlc.narg(cached_read_tokens),
       cached_write_tokens = sqlc.narg(cached_write_tokens)
where id = sqlc.arg(id);

-- name: CancelQueuedTurn :exec
update turns set state = 'cancelled', ended_at = now(6), cancel_requested_at = coalesce(cancel_requested_at, now(6))
where id = ?;

-- name: AskTurnToStop :exec
update turns set cancel_requested_at = coalesce(cancel_requested_at, now(6)) where id = ?;

-- name: LockTurnsToExpire :many
select id from turns
where state = 'queued' and created_at < now(6) - interval sqlc.arg(microseconds) microsecond
order by created_at, id
for update;

-- name: ExpireTurn :exec
update turns set state = 'expired', ended_at = now(6) where id = ?;

-- name: EndTurn :exec
update turns set ended_at = now(6), state = sqlc.arg(state), failure_reason = sqlc.narg(failure_reason),
       failure_message = nullif(sqlc.narg(failure_message), '')
where id = sqlc.arg(id);

-- name: AddTurnItem :exec
insert into turn_items (turn_id, seq, item) values (?, ?, ?);

-- name: ListTurnItems :many
select turn_id, item from turn_items where turn_id in (sqlc.slice('turn_ids')) order by turn_id, seq;

-- name: AddApproval :exec
-- Does nothing if the request exists, since a runner may report a request
-- again.
insert into approvals (turn_id, id, kind, request) values (?, ?, ?, ?)
on duplicate key update turn_id = turn_id;

-- name: GetApproval :one
select * from approvals where turn_id = ? and id = ?;

-- name: ResolveApproval :execrows
-- Records the request's outcome, unless the request was already resolved.
update approvals set outcome = sqlc.arg(outcome), resolved_at = now(6)
where turn_id = sqlc.arg(turn_id) and id = sqlc.arg(id) and resolved_at is null;

-- name: AnswerApproval :execrows
-- Records the chosen option, unless the request has an answer already or is
-- resolved, or its turn has ended.
update approvals set option_id = sqlc.arg(option_id), answered_at = now(6), answered_by = sqlc.narg(answered_by)
where approvals.turn_id = sqlc.arg(turn_id) and approvals.id = sqlc.arg(id)
  and approvals.answered_at is null and approvals.resolved_at is null
  and exists (select 1 from turns where turns.id = approvals.turn_id and turns.ended_at is null);

-- name: SurfaceCalls :many
-- Lists the turn's calls that waited on surfaces, the last first.
select id, request from approvals
where turn_id = ? and kind = 'surface'
order by requested_at desc;

-- name: AnswerSurface :execrows
-- Records what a person said, unless the call has an answer already or is
-- resolved, or its turn has ended.
update approvals set answer = sqlc.arg(answer), answered_at = now(6), answered_by = sqlc.narg(answered_by)
where approvals.turn_id = sqlc.arg(turn_id) and approvals.id = sqlc.arg(id)
  and approvals.answered_at is null and approvals.resolved_at is null
  and exists (select 1 from turns where turns.id = approvals.turn_id and turns.ended_at is null);

-- name: WaitingApprovals :many
select request from approvals
where turn_id = ? and kind = 'approval' and answered_at is null and resolved_at is null
order by requested_at, id;

-- name: WaitingSurfaces :many
select request from approvals
where turn_id = ? and kind = 'surface' and answered_at is null and resolved_at is null
order by requested_at, id;

-- name: WaitingRequests :many
select id, kind, request, requested_at from approvals
where turn_id = ? and answered_at is null and resolved_at is null
order by requested_at, id;

-- name: WaitedForAnswers :one
-- The microseconds during which at least one of the turn's requests waited
-- for an answer, until now if one waits. A request resolved without an answer
-- waited until it was resolved. Each request adds the time that it waited
-- after those made before it.
with waits as (
    select id, requested_at, coalesce(answered_at, resolved_at, now(6)) as waited_until
    from approvals where turn_id = ?
), added as (
    select waited_until, greatest(requested_at, coalesce(max(waited_until) over (
        order by requested_at, id rows between unbounded preceding and 1 preceding), requested_at)) as since
    from waits
)
select cast(coalesce(sum(timestampdiff(microsecond, since, waited_until)), 0) as signed) as waited
from added where waited_until > since;

-- name: Answers :many
-- Lists the answers not yet delivered to the harnesses of unfinished turns:
-- those of the turn, or of all turns if turn_id is null. Only dispatched
-- turns have requests, and they are found by their state, which has an
-- index: the requests of all turns that have ended are not read.
select approvals.turn_id, approvals.id, approvals.kind, coalesce(approvals.option_id, '') as option_id, approvals.answer
from turns
join approvals on approvals.turn_id = turns.id
where turns.state in ('dispatching', 'running')
  and approvals.answered_at is not null and approvals.resolved_at is null
  and (sqlc.narg(turn_id) is null or approvals.turn_id = sqlc.narg(turn_id));

-- name: GetUserBySubject :one
select * from users where subject = ?;

-- name: FreeUsername :exec
-- Takes the username from any other user, since the provider has given it to
-- the user with the subject.
update users set username = null where username = sqlc.arg(username) and subject <> sqlc.arg(subject);

-- name: CreateUser :exec
insert into users (id, subject, username, display_name) values (?, ?, ?, ?);

-- name: UpdateUser :execrows
-- Updates the user with the subject. A null username keeps the current one.
update users set username = coalesce(sqlc.narg(username), username), display_name = sqlc.arg(display_name)
where subject = sqlc.arg(subject);

-- name: ListRoles :many
select * from roles order by name;

-- name: GetRole :one
select * from roles where name = ?;

-- name: SetRole :exec
update roles set permissions = sqlc.arg(permissions), updated_at = now(6), updated_by = sqlc.narg(updated_by)
where name = sqlc.arg(name);

-- name: IsMember :one
-- Reports whether the user who has the username is a member of the project.
select exists (
    select 1 from project_members
    join users on users.id = project_members.user_id
    where project_members.project_id = sqlc.arg(project_id) and users.username = sqlc.arg(username)
);

-- name: AddMember :execrows
insert into project_members (id, project_id, username, group_name, role, permissions, updated_by)
select sqlc.arg(id), projects.id, sqlc.narg(username), sqlc.narg(group_name),
       sqlc.narg(role), sqlc.narg(permissions), sqlc.narg(updated_by)
from projects where projects.id = sqlc.arg(project_id);

-- name: DropMembersBeforeClaim :exec
-- Deletes the membership of the user who has the username in each project
-- that awaits a member under it, so that the awaited member takes its place.
delete member from project_members as member
join project_members as awaited on awaited.project_id = member.project_id and awaited.username = sqlc.arg(username)
join users on users.id = member.user_id and users.username = sqlc.arg(username);

-- name: ClaimMembers :exec
-- Gives the members awaited under the username to the user who has it.
update project_members
join users on users.username = project_members.username
set project_members.user_id = users.id, project_members.username = null
where project_members.username = sqlc.arg(username);

-- name: SetMember :exec
update project_members
set role = sqlc.narg(role), permissions = sqlc.narg(permissions), updated_at = now(6), updated_by = sqlc.narg(updated_by)
where id = sqlc.arg(id);

-- name: RemoveMember :execrows
delete from project_members where id = ?;

-- name: GetMember :one
select project_members.*, users.subject, users.username as user_username, users.display_name, users.created_at as user_created_at
from project_members left join users on users.id = project_members.user_id
where project_members.id = ?;

-- name: ListMembers :many
select project_members.*, users.subject, users.username as user_username, users.display_name, users.created_at as user_created_at
from project_members left join users on users.id = project_members.user_id
where project_members.project_id = ?
order by project_members.created_at, project_members.id;

-- name: ListProjects :many
select * from projects order by created_at, id;

-- name: ListProjectsOfMember :many
select projects.* from projects
where exists (
    select 1 from project_members
    where project_members.project_id = projects.id
      and (project_members.user_id = sqlc.narg(user_id) or project_members.group_name in (sqlc.slice(group_names)))
)
order by projects.created_at, projects.id;

-- name: ListPermissions :many
-- Returns, for each member of the project that is the user or one of the
-- groups, its own permissions or its role's.
select cast(coalesce(project_members.permissions, roles.permissions) as json) as permissions
from project_members left join roles on roles.name = project_members.role
where project_members.project_id = sqlc.arg(project_id)
  and (project_members.user_id = sqlc.narg(user_id) or project_members.group_name in (sqlc.slice(group_names)));
