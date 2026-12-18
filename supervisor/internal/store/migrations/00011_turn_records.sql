-- +goose Up
set local lock_timeout = '5s';

-- The message that began each turn, as the client sent it: JSON, with its
-- parts in order.
create table turn_messages (
    turn_id uuid primary key references turns (id),
    message jsonb not null
);

-- What the agent said and did in each turn, in the order in which each item
-- began, as the turn's events have it once the turn has ended. An item is an
-- object with a type, as the activity extension tells it.
create table turn_items (
    turn_id uuid not null references turns (id),
    seq integer not null,
    item jsonb not null,
    primary key (turn_id, seq)
);

alter table turns add column record_incomplete boolean not null default false;

-- +goose Down
set local lock_timeout = '5s';

alter table turns drop column record_incomplete;
drop table turn_items;
drop table turn_messages;
