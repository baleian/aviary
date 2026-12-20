-- +goose Up
set local lock_timeout = '5s';

-- The manifest pins each field to its generation, length, format and digest.
-- A segment boundary has no meaning outside this table.
alter table turn_items add column sources jsonb not null default '{}';

create table turn_segments (
    turn_id uuid not null,
    seq integer not null,
    field text not null check (field <> ''),
    generation bigint not null check (generation > 0),
    start_byte bigint not null check (start_byte >= 0),
    body bytea not null check (octet_length(body) between 1 and 65536),
    digest bytea not null check (octet_length(digest) = 32),
    primary key (turn_id, seq, field, generation, start_byte),
    foreign key (turn_id, seq) references turn_items on delete cascade
);

-- +goose Down
set local lock_timeout = '5s';

drop table turn_segments;
alter table turn_items drop column sources;
