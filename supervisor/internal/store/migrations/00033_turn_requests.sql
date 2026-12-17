-- +goose Up
set local lock_timeout = '5s';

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
set local lock_timeout = '5s';

drop table turn_requests;
