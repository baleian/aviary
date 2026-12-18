-- +goose Up
set local lock_timeout = '5s';

-- The token usage that the harnesses reported for the turns of each session
-- that have ended, summed. A kind that only some harnesses report is null
-- until a turn reports it.
alter table sessions
    add column total_tokens bigint not null default 0,
    add column input_tokens bigint not null default 0,
    add column output_tokens bigint not null default 0,
    add column thought_tokens bigint,
    add column cached_read_tokens bigint,
    add column cached_write_tokens bigint;

-- The same sums over the sessions of each agent that has had usage. They are
-- kept apart from the agents, so that a turn that ends neither changes nor
-- locks its agent.
create table agent_usage (
    agent_id uuid primary key references agents (id),
    total_tokens bigint not null,
    input_tokens bigint not null,
    output_tokens bigint not null,
    thought_tokens bigint,
    cached_read_tokens bigint,
    cached_write_tokens bigint
);

-- Count usage only on the transition to a terminal state. A fork inserts
-- already ended turns and must not charge the agent twice.
-- +goose StatementBegin
create function aviary_add_usage() returns trigger language plpgsql as $$
begin
    with session as (
        update sessions set total_tokens = total_tokens + new.total_tokens,
               input_tokens = input_tokens + coalesce(new.input_tokens, 0),
               output_tokens = output_tokens + coalesce(new.output_tokens, 0),
               thought_tokens = coalesce(thought_tokens + new.thought_tokens, thought_tokens, new.thought_tokens),
               cached_read_tokens = coalesce(cached_read_tokens + new.cached_read_tokens, cached_read_tokens, new.cached_read_tokens),
               cached_write_tokens = coalesce(cached_write_tokens + new.cached_write_tokens, cached_write_tokens, new.cached_write_tokens)
        where id = new.session_id
        returning agent_id
    )
    insert into agent_usage (agent_id, total_tokens, input_tokens, output_tokens, thought_tokens, cached_read_tokens, cached_write_tokens)
    select agent_id, new.total_tokens, coalesce(new.input_tokens, 0), coalesce(new.output_tokens, 0),
           new.thought_tokens, new.cached_read_tokens, new.cached_write_tokens from session
    on conflict (agent_id) do update set total_tokens = agent_usage.total_tokens + excluded.total_tokens,
        input_tokens = agent_usage.input_tokens + excluded.input_tokens,
        output_tokens = agent_usage.output_tokens + excluded.output_tokens,
        thought_tokens = coalesce(agent_usage.thought_tokens + excluded.thought_tokens, agent_usage.thought_tokens, excluded.thought_tokens),
        cached_read_tokens = coalesce(agent_usage.cached_read_tokens + excluded.cached_read_tokens, agent_usage.cached_read_tokens, excluded.cached_read_tokens),
        cached_write_tokens = coalesce(agent_usage.cached_write_tokens + excluded.cached_write_tokens, agent_usage.cached_write_tokens, excluded.cached_write_tokens);
    return null;
end
$$;
-- +goose StatementEnd

create trigger turns_usage after update of ended_at on turns
    for each row when (old.ended_at is null and new.ended_at is not null and new.total_tokens is not null)
    execute function aviary_add_usage();

-- +goose Down
set local lock_timeout = '5s';

drop trigger turns_usage on turns;
drop function aviary_add_usage();
drop table agent_usage;
alter table sessions
    drop column total_tokens,
    drop column input_tokens,
    drop column output_tokens,
    drop column thought_tokens,
    drop column cached_read_tokens,
    drop column cached_write_tokens;
