-- A chat that shows every incident, not only those somebody was paged for, and since when. It
-- doesn't get what was over before that. Another bot or chat starts afresh.
CREATE TABLE chat_follows (
    channel_id TEXT PRIMARY KEY REFERENCES channels(id) ON DELETE CASCADE,
    revision TEXT NOT NULL,
    since BIGINT NOT NULL
);
