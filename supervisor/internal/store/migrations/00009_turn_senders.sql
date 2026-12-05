-- +goose Up
set local lock_timeout = '5s';

-- Where callers sign in, the person or service that sent a turn's message:
-- the issuer of its token, and its subject there. The turn's requests carry
-- its token, are logged as its, and its agents call agents as it. A turn sent
-- where callers do not sign in has no sender.
alter table turns
    add column sender_issuer text,
    add column sender_subject text;

-- The turns of the sessions before have their sessions' owners as senders.
update turns set sender_issuer = sessions.owner_issuer, sender_subject = sessions.owner_subject
from sessions where sessions.id = turns.session_id and sessions.owner_subject is not null;

-- +goose Down
set local lock_timeout = '5s';

alter table turns
    drop column sender_issuer,
    drop column sender_subject;
