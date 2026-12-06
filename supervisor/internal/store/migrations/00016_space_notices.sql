-- +goose Up
set local lock_timeout = '5s';

-- Tells the Supervisors of a space's change, as aviary_notify_change of the
-- migration 00015 tells the others: its creation, and its deletion.
create trigger spaces_changed after insert or update or delete on spaces
    for each row execute function aviary_notify_change('space', 'id', 'id');

-- +goose Down
set local lock_timeout = '5s';

drop trigger spaces_changed on spaces;
