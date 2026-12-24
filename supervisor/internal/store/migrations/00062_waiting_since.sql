-- +goose Up
set local lock_timeout = '5s';

-- When the session began to wait for an answer. Turns and background work can
-- ask at the same time, and the wait lasts until none of their requests is
-- open.
alter table session_status add column waiting_since timestamptz;
update session_status st set waiting_since = coalesce(
    (select t.waiting_since from turns t where t.session_id = st.session_id and t.seq = st.waiting_seq),
    st.active_at)
where st.status = 'waiting';

-- A trigger that runs before the update cannot read the generated status.
-- +goose StatementBegin
create function aviary_waiting_since() returns trigger language plpgsql as $$
begin
    new.waiting_since := case when new.waiting_seq is not null or new.asking
                              then coalesce(old.waiting_since, statement_timestamp()) end;
    return new;
end
$$;
-- +goose StatementEnd

create trigger session_status_waits before update of waiting_seq, asking on session_status
    for each row execute function aviary_waiting_since();

create index session_status_waiting on session_status (agent_id, waiting_since, session_id)
    where status = 'waiting';

-- +goose Down
set local lock_timeout = '5s';

drop index session_status_waiting;
drop trigger session_status_waits on session_status;
drop function aviary_waiting_since();
alter table session_status drop column waiting_since;
