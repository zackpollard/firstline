CREATE TABLE chat_links (
    digest TEXT PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    bot TEXT NOT NULL,
    kind TEXT NOT NULL,
    config_enc TEXT NOT NULL,
    expires BIGINT NOT NULL,
    account TEXT NOT NULL DEFAULT ''
);
CREATE INDEX chat_links_expiry ON chat_links(expires);

CREATE TABLE chat_posts (
    channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    revision TEXT NOT NULL,
    incident_id TEXT NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
    item TEXT NOT NULL,
    message BIGINT NOT NULL,
    thread BIGINT NOT NULL,
    fingerprint TEXT NOT NULL,
    PRIMARY KEY(channel_id,revision,incident_id,item)
);
CREATE TABLE chat_actions (
    digest TEXT PRIMARY KEY,
    channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    revision TEXT NOT NULL,
    incident_id TEXT NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
    account TEXT NOT NULL,
    message BIGINT NOT NULL,
    action TEXT NOT NULL,
    expires BIGINT NOT NULL
);
CREATE INDEX chat_actions_expiry ON chat_actions(expires);

-- Only follow incidents actually paged to this bot and destination.
CREATE TABLE chat_routes (
    delivery_id TEXT PRIMARY KEY REFERENCES page_deliveries(id) ON DELETE CASCADE,
    channel_id TEXT NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
    revision TEXT NOT NULL
);
CREATE INDEX chat_routes_destination ON chat_routes(channel_id,revision);

ALTER TABLE questions ADD COLUMN answered_via TEXT NOT NULL DEFAULT '';
ALTER TABLE tool_calls ADD COLUMN decided_via TEXT NOT NULL DEFAULT '';

CREATE TABLE chat_members (
    channel_id TEXT PRIMARY KEY REFERENCES channels(id) ON DELETE CASCADE,
    revision TEXT NOT NULL,
    account TEXT NOT NULL
);
