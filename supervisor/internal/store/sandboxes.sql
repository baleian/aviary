select id, active_at, ended_at,
       sandbox, sandbox_uid, sandbox_version, coalesce(sandbox_state, '')
from sessions
where sandbox is not null;
