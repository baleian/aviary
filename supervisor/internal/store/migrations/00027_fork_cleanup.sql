-- +goose Up
set local lock_timeout = '5s';

-- A lost CreateActor reply leaves a fork's immutable source tag as
-- evidence. Only the snapshot column authorizes deleting a tag.
alter table session_cleanup
    add column fork_source text,
    drop constraint session_cleanup_check,
    add constraint session_cleanup_target check (
        (file_id is not null) <> (sandbox is not null or snapshot is not null or fork_source is not null)
        and (fork_source is null or (fork_source <> '' and sandbox is null))
    );

-- Earlier deletions implicitly included the session's own tag.
update session_cleanup set snapshot = sandbox where sandbox is not null and snapshot is null;

-- +goose Down
set local lock_timeout = '5s';

-- Leave unresolved work intact if it cannot be represented after downgrade.
-- +goose StatementBegin
do $$
begin
    if exists (select from session_cleanup where fork_source is not null) then
        raise exception 'finish pending fork cleanup before downgrading';
    end if;
end $$;
-- +goose StatementEnd
alter table session_cleanup
    drop column fork_source,
    add constraint session_cleanup_check check ((file_id is not null) <> (sandbox is not null or snapshot is not null));
