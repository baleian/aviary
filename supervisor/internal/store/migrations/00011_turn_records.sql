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

-- When the items of an ended turn were written, and whether the event log had
-- lost the turn's events by then, so that its items are missing.
alter table turns
    add column recorded_at timestamptz,
    add column record_incomplete boolean not null default false;

-- What was said in the turns that have ended is no longer kept, beyond what
-- the event log still has for a while.
update turns set recorded_at = ended_at, record_incomplete = started_at is not null
where ended_at is not null;

-- For the ended turns whose items are yet to be written.
create index turns_unrecorded on turns (ended_at) where ended_at is not null and recorded_at is null;

-- +goose Down
set local lock_timeout = '5s';

drop index turns_unrecorded;
alter table turns drop column record_incomplete, drop column recorded_at;
drop table turn_items;
drop table turn_messages;
