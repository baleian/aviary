-- +goose Up
set local lock_timeout = '5s';

-- A provider's key may be sealed with one of the installation's keys, in
-- place of the key in plain text. A header's value may be sealed the same
-- way: its object in headers then has "sealed" in place of "value".
alter table providers
    add column api_key_sealed bytea,
    add constraint providers_one_key check (api_key is null or api_key_sealed is null);

-- +goose Down
set local lock_timeout = '5s';

alter table providers drop column api_key_sealed;
