-- +goose Up
set local lock_timeout = '5s';

-- The first question starts a wait and turns_changed announces it. Further
-- requests and answers can change what a client should show without moving
-- the wait clock. PostgreSQL folds identical notices in the same transaction.
-- +goose StatementBegin
create function aviary_notify_request() returns trigger language plpgsql as $$
begin
    perform pg_notify('aviary_changes', json_build_object(
        'kind', 'session', 'id', session_id, 'space', null)::text)
    from turns where id = new.turn_id and waiting_since is not null;
    return null;
end
$$;
-- +goose StatementEnd

create trigger requests_changed after insert or update of answered_at, resolved_seq on turn_requests
    for each row execute function aviary_notify_request();

-- +goose Down
set local lock_timeout = '5s';

drop trigger requests_changed on turn_requests;
drop function aviary_notify_request();
