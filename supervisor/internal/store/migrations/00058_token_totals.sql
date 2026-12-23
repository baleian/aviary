-- +goose Up
set local lock_timeout = '5s';

-- Keep totals separate so finishing a turn never locks its agent.
create table agent_usage (
    agent_id uuid primary key references agents (id),
    total_tokens bigint not null,
    input_tokens bigint not null,
    output_tokens bigint not null,
    thought_tokens bigint,
    cached_read_tokens bigint,
    cached_write_tokens bigint
);

-- +goose StatementBegin
create function aviary_add_usage(session uuid, total bigint, input bigint, output bigint,
                                 thought bigint, cached_read bigint, cached_write bigint) returns void language plpgsql as $$
begin
    with used as (
        update sessions set total_tokens = total_tokens + total,
               input_tokens = input_tokens + coalesce(input, 0),
               output_tokens = output_tokens + coalesce(output, 0),
               thought_tokens = coalesce(thought_tokens + thought, thought_tokens, thought),
               cached_read_tokens = coalesce(cached_read_tokens + cached_read, cached_read_tokens, cached_read),
               cached_write_tokens = coalesce(cached_write_tokens + cached_write, cached_write_tokens, cached_write)
        where id = session
        returning agent_id
    )
    insert into agent_usage (agent_id, total_tokens, input_tokens, output_tokens, thought_tokens, cached_read_tokens, cached_write_tokens)
    select agent_id, total, coalesce(input, 0), coalesce(output, 0), thought, cached_read, cached_write from used
    on conflict (agent_id) do update set total_tokens = agent_usage.total_tokens + excluded.total_tokens,
        input_tokens = agent_usage.input_tokens + excluded.input_tokens,
        output_tokens = agent_usage.output_tokens + excluded.output_tokens,
        thought_tokens = coalesce(agent_usage.thought_tokens + excluded.thought_tokens, agent_usage.thought_tokens, excluded.thought_tokens),
        cached_read_tokens = coalesce(agent_usage.cached_read_tokens + excluded.cached_read_tokens, agent_usage.cached_read_tokens, excluded.cached_read_tokens),
        cached_write_tokens = coalesce(agent_usage.cached_write_tokens + excluded.cached_write_tokens, agent_usage.cached_write_tokens, excluded.cached_write_tokens);
end
$$;
-- +goose StatementEnd

-- Count usage on the transition to a terminal state.
-- +goose StatementBegin
create function aviary_add_turn_usage() returns trigger language plpgsql as $$
begin
    perform aviary_add_usage(new.session_id, new.total_tokens, new.input_tokens, new.output_tokens,
                             new.thought_tokens, new.cached_read_tokens, new.cached_write_tokens);
    return null;
end
$$;
-- +goose StatementEnd

create trigger turns_usage after update of ended_at on turns
    for each row when (old.ended_at is null and new.ended_at is not null and new.total_tokens is not null)
    execute function aviary_add_turn_usage();

-- +goose Down
set local lock_timeout = '5s';

drop trigger turns_usage on turns;
drop function aviary_add_turn_usage();
drop function aviary_add_usage(uuid, bigint, bigint, bigint, bigint, bigint, bigint);
drop table agent_usage;
