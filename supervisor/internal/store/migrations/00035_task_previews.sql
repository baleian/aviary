-- +goose Up
set local lock_timeout = '5s';

-- JSON key order can change on a fork. Project the sender's ID alongside
-- the preview so a history read never has to parse the original message.
alter table turn_messages add column preview_message_id text generated always as
    (case when octet_length(message::text) > 8192 then message ->> 'messageId' end) stored;

-- Surface headers have only id and type, plus asked when a call waited
-- for input. Match the header without decoding unrelated tool IDs.
create index turn_surfaces on turn_items (turn_id, seq)
    where item::text like '{"id":%,"type":"surface"}';

-- +goose Down
set local lock_timeout = '5s';

drop index turn_surfaces;
alter table turn_messages drop column preview_message_id;
