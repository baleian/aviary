-- +goose Up
set local lock_timeout = '5s';

-- Approval requests and calls waiting on surfaces share the runner's
-- request IDs. An answer is deliverable until the runner resolves it.
create table turn_requests (
    turn_id uuid not null references turns (id) on delete cascade,
    request_id text not null,
    request_seq bigint not null check (request_seq > 0),
    item_seq integer not null check (item_seq > 0),
    surface_id text not null,
    request json,
    answered_at timestamptz,
    answer_message_id text,
    answer_hash bytea,
    message json,
    answered_by json,
    option_id text,
    reply json,
    resolved_seq bigint,
    cancelled boolean not null default false,
    primary key (turn_id, request_id),
    check (resolved_seq is null or resolved_seq > request_seq),
    check (not cancelled or resolved_seq is not null),
    check (resolved_seq is not null or request is not null),
    check ((answered_at is null) = (answer_message_id is null)),
    check ((answered_at is null) = (answer_hash is null)),
    check (answered_at is null or resolved_seq is not null or
           (message is not null and case when surface_id = '' then option_id is not null else reply is not null end))
);

create index turn_requests_open on turn_requests (turn_id, request_seq) where resolved_seq is null;
create unique index turn_requests_answers on turn_requests (turn_id, answer_message_id)
    where answer_message_id is not null;

-- +goose Down
set local lock_timeout = '5s';

drop table turn_requests;
