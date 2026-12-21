CREATE TABLE github_app (
    singleton INTEGER PRIMARY KEY,
    revision TEXT NOT NULL,
    details TEXT NOT NULL,
    key_enc TEXT NOT NULL
);
INSERT INTO github_app VALUES (1, '', '{}', '');
CREATE TABLE github_states (
    digest TEXT PRIMARY KEY,
    session_id TEXT NOT NULL,
    user_id TEXT NOT NULL,
    expires BIGINT NOT NULL,
    server TEXT NOT NULL,
    revision TEXT NOT NULL
);
ALTER TABLE repositories ADD COLUMN github_app BOOLEAN NOT NULL DEFAULT FALSE;
