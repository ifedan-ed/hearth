-- TalkDialInForSync. Zero rows while off, one while set or retiring.
SELECT numbers, trunk_addresses FROM talk_dialin_settings WHERE one FOR UPDATE;
