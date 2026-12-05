-- +goose Up
set local lock_timeout = '5s';

-- A provider's key may be the name of a key in the secret store of the
-- provider's space, in place of the key itself. A header's value may be named
-- the same way: its object in headers then has "ref".
alter table providers
    add column api_key_ref text,
    drop constraint providers_one_key,
    add constraint providers_one_key check (num_nonnulls(api_key, api_key_sealed, api_key_ref) <= 1),
    drop constraint providers_user_token,
    add constraint providers_user_token check (auth = 'fixed' or num_nonnulls(api_key, api_key_sealed, api_key_ref) = 0);

-- +goose Down
set local lock_timeout = '5s';

alter table providers
    drop constraint providers_user_token,
    drop constraint providers_one_key,
    drop column api_key_ref,
    add constraint providers_one_key check (api_key is null or api_key_sealed is null),
    add constraint providers_user_token check (auth = 'fixed' or (api_key is null and api_key_sealed is null));
