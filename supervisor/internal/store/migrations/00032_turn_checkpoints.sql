-- +goose Up
set local lock_timeout = '5s';

-- Runner events through recorded_seq are durable. Some events are only
-- for the session, so the turn's last output can be earlier.
alter table turns
    add column recorded_seq bigint not null default 0,
    add column last_output_seq bigint not null default 0,
    add column writer_id uuid,
    add column record_revision bigint not null default 0,
    add constraint turns_output_position check (last_output_seq between 0 and recorded_seq);

-- Preserve JSON escapes, including NULs in tool IDs. The runner's message
-- ID distinguishes consecutive messages but is not part of the public item.
alter table turn_items
    alter column item type json using item::json,
    add column message_id text not null default '';

-- A checkpoint alone does not change the session shown to a caller.
drop trigger turns_changed on turns;
create trigger turns_changed after insert or delete or update of
    state, started_at, cancel_requested_at, ended_at, waiting_since, failure_reason,
    recorded_at, record_incomplete, forgotten_at, forgotten_after on turns
    for each row execute function aviary_notify_change('session', 'session_id');

-- +goose Down
set local lock_timeout = '5s';

drop trigger turns_changed on turns;
create trigger turns_changed after insert or update or delete on turns
    for each row execute function aviary_notify_change('session', 'session_id');

alter table turn_items
    drop column message_id,
    alter column item type jsonb using item::jsonb;

alter table turns
    drop column record_revision,
    drop column writer_id,
    drop column last_output_seq,
    drop column recorded_seq;
