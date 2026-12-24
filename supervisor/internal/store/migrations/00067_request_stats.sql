-- +goose Up
set local lock_timeout = '5s';

-- What a follow-up took, as a turn keeps it: the usage of a period has both.
alter table session_work
    add column total_tokens bigint,
    add column input_tokens bigint,
    add column output_tokens bigint,
    add column thought_tokens bigint,
    add column cached_read_tokens bigint,
    add column cached_write_tokens bigint;

-- Until now only the event that ended the follow-up had it. PostgreSQL cannot
-- read JSON with an escaped NUL. Clients need not hear of the change.
alter table session_work disable trigger work_changed;
update session_work w set
    total_tokens = coalesce((told.usage ->> 'total_tokens')::bigint, 0),
    input_tokens = coalesce((told.usage ->> 'input_tokens')::bigint, 0),
    output_tokens = coalesce((told.usage ->> 'output_tokens')::bigint, 0),
    thought_tokens = (told.usage ->> 'thought_tokens')::bigint,
    cached_read_tokens = (told.usage ->> 'cached_read_tokens')::bigint,
    cached_write_tokens = (told.usage ->> 'cached_write_tokens')::bigint
from (
    select session_id, stream_id, work,
           case when position('\u0000' in body) = 0 then body::json #> '{data,usage}' end as usage
    from (select session_id, stream_id, work, convert_from(body, 'UTF8') as body
          from session_events where name = 'parent.idle') ended
) told
where w.session_id = told.session_id and w.stream_id = told.stream_id and w.start_seq = told.work
  and w.parent is not null and json_typeof(told.usage) = 'object';
alter table session_work enable trigger work_changed;

create index session_work_usage on session_work (started_at) where total_tokens is not null;

-- Statistics look turns up by their time alone. With a second column the
-- planner expects them all over the table, and reads all of it for a week.
drop index turns_created_at;
create index turns_created_at on turns (created_at);

-- +goose Down
set local lock_timeout = '5s';

drop index turns_created_at;
create index turns_created_at on turns (created_at, session_id);
drop index session_work_usage;
alter table session_work
    drop column total_tokens, drop column input_tokens, drop column output_tokens,
    drop column thought_tokens, drop column cached_read_tokens, drop column cached_write_tokens;
