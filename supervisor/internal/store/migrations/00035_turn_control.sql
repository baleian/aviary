-- +goose Up
set local lock_timeout = '5s';

-- Recovery and stop confirmation never overlap. After a stop decision the
-- runner still requires its original control sequence for read-only probes.
alter table turns
    add column control_deadline timestamptz,
    add column stop_control_seq bigint,
    add constraint turns_control check (
        (control_deadline is null or state = 'running')
        and (stop_control_seq is not null) = (state = 'running' and failure_reason is not null)
        and (stop_control_seq is null or (stop_control_seq > 0 and control_deadline is not null))
    );

-- +goose Down
set local lock_timeout = '5s';

alter table turns drop column stop_control_seq, drop column control_deadline;
