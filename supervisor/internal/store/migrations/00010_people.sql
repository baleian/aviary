-- +goose Up
set local lock_timeout = '5s';

-- Where callers sign in, the people and services that send messages, by the
-- issuer of their tokens and their subject there, with their names from the
-- claim that the installation names, as their latest messages' tokens have
-- them.
create table people (
    issuer text not null,
    subject text not null,
    name text not null,
    primary key (issuer, subject)
);

-- +goose Down
set local lock_timeout = '5s';

drop table people;
