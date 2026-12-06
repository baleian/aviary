-- +goose Up
set local lock_timeout = '5s';

-- Where callers sign in, the person or service that first asked a turn to
-- stop: the issuer of its token, and its subject there. A turn that stopped
-- for another reason, such as its space's deletion, has none.
alter table turns
    add column cancelled_by_issuer text,
    add column cancelled_by_subject text;

-- +goose Down
set local lock_timeout = '5s';

alter table turns
    drop column cancelled_by_issuer,
    drop column cancelled_by_subject;
