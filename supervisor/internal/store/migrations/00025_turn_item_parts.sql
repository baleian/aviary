-- +goose Up
set local lock_timeout = '5s';

-- Once an item splits, turn_items holds its fixed prefix. start_at
-- counts decoded UTF-8 bytes for text and blocks for other content.
create table turn_item_parts (
    turn_id uuid not null,
    seq integer not null,
    start_at bigint not null check (start_at > 0),
    body json not null check (json_typeof(body) in ('string', 'array')),
    primary key (turn_id, seq, start_at),
    foreign key (turn_id, seq) references turn_items (turn_id, seq) on delete cascade
);

-- Older readers would silently return just the first part.
update schema_floor set version = 25;

-- +goose Down
set local lock_timeout = '5s';

lock table turn_item_parts in access exclusive mode;
-- +goose StatementBegin
do $$
begin
    if exists (select from turn_item_parts) then
        raise exception 'cannot remove saved message continuations';
    end if;
end;
$$;
-- +goose StatementEnd
drop table turn_item_parts;
update schema_floor set version = 0;
