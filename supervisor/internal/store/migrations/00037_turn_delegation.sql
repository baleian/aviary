-- +goose Up
set local lock_timeout = '5s';

-- An agent can call into an existing session. Keep the calling turn and
-- the original request even if either session is later deleted.
alter table turns
    add column parent_turn_id uuid,
    add column root_turn_id uuid,
    add constraint turns_delegation check (
        (parent_turn_id is null and root_turn_id is null)
        or (parent_turn_id is not null and root_turn_id is not null
            and parent_turn_id <> id and root_turn_id <> id)
    );

create index turns_delegated on turns (root_turn_id) where root_turn_id is not null;

-- +goose Down
set local lock_timeout = '5s';

alter table turns drop column parent_turn_id, drop column root_turn_id;
