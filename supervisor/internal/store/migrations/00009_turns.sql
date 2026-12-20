-- +goose Up
-- seq orders turns in one session. The dispatch slot stays occupied
-- through stop confirmation, including quarantine.
create table turns (
    id uuid primary key,
    session_id uuid not null references sessions (id),
    seq integer not null,
    state text not null,
    created_at timestamptz not null default now(),
    dispatched_at timestamptz,
    started_at timestamptz,
    cancel_requested_at timestamptz,
    ended_at timestamptz,
    -- Overlapping questions pause the clock once. waited counts seconds
    -- in closed intervals and waiting_since starts the current one.
    waiting_since timestamptz,
    waited double precision not null default 0,
    stop_reason text,
    failure_reason text,
    failure_message text,
    total_tokens bigint,
    input_tokens bigint,
    output_tokens bigint,
    thought_tokens bigint,
    cached_read_tokens bigint,
    cached_write_tokens bigint,
    sender_issuer text,
    sender_subject text,
    record_incomplete boolean not null default false,
    forgotten_at timestamptz,
    forgotten_after text,
    cancelled_by_issuer text,
    cancelled_by_subject text,
    failure_data jsonb,

    -- A runner event can advance the checkpoint without producing output.
    recorded_seq bigint not null default 0,
    last_output_seq bigint not null default 0,
    writer_id uuid,
    record_revision bigint not null default 0,
    execution_id uuid,
    -- A fork copies the grant decision without taking over the execution.
    copied_after_grant boolean not null default false,
    outcome_unknown boolean not null default false,
    -- The deadline bounds recovery until a stop decision, then confirmation.
    -- Probes use the original stop sequence even after a writer change.
    control_deadline timestamptz,
    stop_control_seq bigint,
    -- A replay must match the saved prefix and the advertised end.
    record_digest bytea,
    replay_through bigint not null default 0,
    replay_finished boolean not null default false,

    unique (session_id, seq),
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
create index turns_ended on turns (session_id, ended_at);
create index turns_queued on turns (created_at, id) where state = 'queued';
create index turns_created_at on turns (created_at, session_id);

create table turn_messages (
    turn_id uuid primary key references turns (id),
    message jsonb not null
);

-- Items keep their first position as later events update them. Use json
-- to preserve escapes such as a NUL in a tool ID.
create table turn_items (
    turn_id uuid not null references turns (id),
    seq integer not null,
    item json not null,
    message_id text not null default '',
    primary key (turn_id, seq)
);

-- Approval requests and calls waiting on surfaces share the runner's
-- request IDs. An answer is deliverable until the runner resolves it.
create table turn_requests (
    turn_id uuid not null,
    request_id text not null check (request_id <> ''),
    request_seq bigint not null check (request_seq > 0),
    item_seq integer not null check (item_seq > 0),
    surface_id text check (surface_id <> ''),
    request json,
    answered_at timestamptz,
    answer_message_id text check (answer_message_id <> ''),
    answer_hash bytea check (octet_length(answer_hash) = 32),
    message json,
    answered_by json,
    option_id text check (option_id <> ''),
    reply json,
    resolved_seq bigint,
    cancelled boolean not null default false,
    primary key (turn_id, request_id),
    foreign key (turn_id, item_seq) references turn_items (turn_id, seq) on delete cascade,
    check (resolved_seq is null or resolved_seq > request_seq),
    check (not cancelled or resolved_seq is not null),
    check (resolved_seq is null or cancelled or answered_at is not null),
    check ((request is not null) = (surface_id is null and resolved_seq is null)),
    check ((answered_at is null) = (answer_message_id is null)),
    check ((answered_at is null) = (answer_hash is null)),
    check ((option_id is not null) = (answered_at is not null and resolved_seq is null and surface_id is null)),
    check ((reply is not null) = (answered_at is not null and resolved_seq is null and surface_id is not null)),
    -- A cancelled surface never gets a public answer item.
    check ((message is not null) = (answered_at is not null and
           (resolved_seq is null or (cancelled and surface_id is not null)))),
    check (answered_by is null or message is not null),
    check (json_typeof(request) = 'object' and json_typeof(reply) = 'object'
           and json_typeof(message) = 'object' and json_typeof(answered_by) = 'object')
);

create index turn_requests_open on turn_requests (turn_id, request_seq) where resolved_seq is null;
create unique index turn_requests_answers on turn_requests (turn_id, answer_message_id)
    where answer_message_id is not null;

-- +goose Down
drop table turn_requests;
drop table turn_items;
drop table turn_messages;
drop table turns;
