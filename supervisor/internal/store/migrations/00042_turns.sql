-- +goose Up
-- seq orders turns in one session. The dispatch slot stays occupied
-- through stop confirmation, including quarantine.
create table turns (
    id uuid primary key,
    session_id uuid not null references sessions (id),
    seq integer not null,
    sender_issuer text,
    sender_subject text,
    -- Delegation can target an existing session. The calling and root
    -- turns may be deleted before the child finishes.
    parent_turn_id uuid,
    root_turn_id uuid,

    state text not null,
    -- A2A paginates by the latest visible transition at millisecond precision.
    status_changed_at timestamptz not null default date_trunc('milliseconds', now()),
    created_at timestamptz not null default now(),
    dispatched_at timestamptz,
    started_at timestamptz,
    ended_at timestamptz,

    -- Overlapping questions pause the clock once. waited counts seconds
    -- in closed intervals and waiting_since starts the current one.
    waiting_since timestamptz,
    waited double precision not null default 0,

    execution_id uuid,
    -- Keep the two dispatch orders independent across restarts.
    dispatched_awake boolean,
    -- A fork copies the grant decision without taking over the execution.
    copied_after_grant boolean not null default false,

    cancel_requested_at timestamptz,
    cancelled_by_issuer text,
    cancelled_by_subject text,
    -- The deadline bounds recovery until a stop decision, then confirmation.
    -- Probes use the original stop sequence even after a writer change.
    control_deadline timestamptz,
    stop_control_seq bigint,

    writer_id uuid,
    record_revision bigint not null default 0,
    -- A runner event can advance the checkpoint without producing output.
    recorded_seq bigint not null default 0,
    last_output_seq bigint not null default 0,
    generated_bytes bigint not null default 0 check (generated_bytes >= 0),
    record_digest bytea,
    record_incomplete boolean not null default false,
    -- A replay must match the saved prefix and the advertised end.
    replay_through bigint not null default 0,
    replay_finished boolean not null default false,

    outcome_unknown boolean not null default false,
    stop_reason text,
    failure_reason text,
    failure_message text,
    failure_data json,
    forgotten_at timestamptz,
    forgotten_after text,

    total_tokens bigint,
    input_tokens bigint,
    output_tokens bigint,
    thought_tokens bigint,
    cached_read_tokens bigint,
    cached_write_tokens bigint,

    unique (session_id, seq),
    constraint turns_delegation check (
        (parent_turn_id is null and root_turn_id is null)
        or (parent_turn_id is not null and root_turn_id is not null
            and parent_turn_id <> id and root_turn_id <> id)
    ),
    constraint turns_state check (
        (ended_at is null and state in ('queued', 'dispatching', 'running'))
        or (ended_at is not null and state in ('completed', 'failed', 'cancelled', 'expired'))
    ),
    constraint turns_output_position check (last_output_seq between 0 and recorded_seq),
    constraint turns_execution check (
        (state <> 'running' or execution_id is not null)
        and (execution_id is null or (state = 'running' or ended_at is not null)
             and execution_id <> '00000000-0000-0000-0000-000000000000'::uuid)
        and (not copied_after_grant or (ended_at is not null and execution_id is null))
        and (not outcome_unknown or ended_at is not null)
    ),
    constraint turns_control check (
        (control_deadline is null or state = 'running')
        and (stop_control_seq is not null) = (state = 'running' and failure_reason is not null)
        and (stop_control_seq is null or (stop_control_seq > 0 and control_deadline is not null))
    ),
    constraint turns_replay_terminal check (not replay_finished or replay_through > recorded_seq),
    constraint turns_replay_range check (
        replay_through = 0 or (state = 'running' and replay_through >= recorded_seq and replay_through > 0)
    ),
    constraint turns_record_digest check (
        (recorded_seq = 0 and record_digest is null) or
        (recorded_seq > 0 and record_digest is not null and octet_length(record_digest) = 32)
    )
);

create unique index turns_dispatched_per_session on turns (session_id) where ended_at is null and state <> 'queued';
create index turns_unfinished on turns (session_id, seq) where ended_at is null;
-- Together with turns_unfinished this covers every turn except successes.
create index turns_unsuccessful on turns (session_id, seq)
    where ended_at is not null and state <> 'completed';
create index turns_ended on turns (session_id, ended_at);
create index turns_queued on turns (created_at, id) where state = 'queued';
create index turns_created_at on turns (created_at, session_id);
create index turns_task_status on turns (session_id, status_changed_at, seq);
create index turns_delegated on turns (root_turn_id) where root_turn_id is not null;
create index turns_last_dispatch on turns (sender_issuer, sender_subject, dispatched_awake, dispatched_at desc)
    where dispatched_awake is not null;

-- +goose Down
drop table turns;
