select id, agent_id, active_at, ended_at, coalesce(snapshot, ''),
       sandbox, sandbox_uid, sandbox_version, coalesce(sandbox_state, '')
from sessions
where sandbox is not null;
