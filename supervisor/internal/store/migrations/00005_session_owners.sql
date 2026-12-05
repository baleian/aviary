-- +goose Up
set local lock_timeout = '5s';

-- Where callers sign in, the person or service that opens a session owns it:
-- the issuer of its token, and its subject there. A session opened where
-- callers do not sign in has no owner.
alter table sessions
    add column owner_issuer text,
    add column owner_subject text;

-- For listing an owner's sessions of an agent by ID.
create index sessions_owner on sessions (agent_id, owner_subject, owner_issuer, id) where owner_subject is not null;

-- +goose Down
set local lock_timeout = '5s';

drop index sessions_owner;
alter table sessions
    drop column owner_issuer,
    drop column owner_subject;
