-- +goose Up
set local lock_timeout = '5s';

-- Preserve JSON escapes, including NULs in tool IDs. The runner's message
-- ID distinguishes consecutive messages but is not part of the public item.
alter table turn_items
    alter column item type json using item::json,
    add column message_id text not null default '';

-- +goose Down
set local lock_timeout = '5s';

alter table turn_items
    drop column message_id,
    alter column item type jsonb using item::jsonb;
