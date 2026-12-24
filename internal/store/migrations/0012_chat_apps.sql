-- What a chat app has sent already, for one that can send the same event twice and has no queue with
-- a place in it. The same row can't be added twice, so an event only counts once.
CREATE TABLE chat_seen (
    bot TEXT NOT NULL,
    event TEXT NOT NULL,
    expires BIGINT NOT NULL,
    PRIMARY KEY(bot,event)
);
CREATE INDEX chat_seen_expiry ON chat_seen(expires);
