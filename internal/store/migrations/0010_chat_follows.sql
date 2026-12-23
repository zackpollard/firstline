-- A chat that shows every incident, not only those somebody was paged for, and since when. It
-- doesn't get what was over before that. Another bot or chat starts afresh.
CREATE TABLE chat_follows (
    channel_id TEXT PRIMARY KEY REFERENCES channels(id) ON DELETE CASCADE,
    revision TEXT NOT NULL,
    since BIGINT NOT NULL
);

-- In a group that several people share, the channel that posted first keeps an incident. What was
-- posted before this counts as the oldest.
ALTER TABLE chat_posts ADD COLUMN created_at BIGINT NOT NULL DEFAULT 0;
CREATE INDEX chat_posts_incident ON chat_posts(incident_id);

-- What was answered since yesterday.
CREATE INDEX questions_answered ON questions(answered_at);
