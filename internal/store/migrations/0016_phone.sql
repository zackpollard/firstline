-- The browser or the app behind a "This device" channel. The channel itself has the push address.
CREATE TABLE devices (
    channel_id TEXT PRIMARY KEY REFERENCES channels(id) ON DELETE CASCADE,
    key_hash   TEXT UNIQUE,               -- what an app looks after its own channel with; a browser has none
    platform   TEXT NOT NULL DEFAULT '',  -- android, or empty for a browser
    version    TEXT NOT NULL DEFAULT '',  -- of the app
    speaks     INTEGER NOT NULL DEFAULT 0, -- the version of docs/apps.md that the app knows
    phone      BOOLEAN NOT NULL DEFAULT FALSE, -- whether it's with somebody at night, unlike a computer
    expired    BOOLEAN NOT NULL DEFAULT FALSE, -- Firstline switched the channel off, because its address was gone
    arrived_at BIGINT                     -- when it last said that something arrived; empty if it never has
);

-- Codes that somebody has on their screen, for an app to scan.
CREATE TABLE pairings (
    code_hash TEXT PRIMARY KEY,
    user_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires   BIGINT NOT NULL
);

-- When a phone that usually says so should have said that the page arrived, and when it did.
ALTER TABLE page_deliveries ADD COLUMN arrive_by BIGINT;
ALTER TABLE page_deliveries ADD COLUMN arrived_at BIGINT;

-- When the test goes out that somebody asked for two hours earlier, to see whether it wakes them.
ALTER TABLE channels ADD COLUMN night_test_at BIGINT;

-- When somebody last heard that this sign-in is about to end.
ALTER TABLE sessions ADD COLUMN warned_at BIGINT;
