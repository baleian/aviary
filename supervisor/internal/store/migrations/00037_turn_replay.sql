-- +goose Up
set local lock_timeout = '5s';

-- A later update can hide a change to an earlier event in the assembled items.
alter table turns
    add column record_digest bytea,
    add column replay_through bigint not null default 0,
    add column replay_finished boolean not null default false,
    add constraint turns_replay_terminal check (not replay_finished or replay_through > recorded_seq),
    add constraint turns_replay_range check (
        replay_through = 0 or (state = 'running' and replay_through >= recorded_seq and replay_through > 0)
    ),
    add constraint turns_record_digest check (
        (recorded_seq = 0 and record_digest is null) or
        (recorded_seq > 0 and record_digest is not null and octet_length(record_digest) = 32)
    );

-- +goose Down
set local lock_timeout = '5s';

alter table turns drop column replay_finished, drop column replay_through, drop column record_digest;
