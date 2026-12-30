-- What an app reported about itself. A problem that hasn't counted yet has no check, and one
-- that's over keeps its row until its check is dropped. Rows go with their monitor and with
-- their check.
CREATE TABLE app_problems (
    monitor_id         TEXT NOT NULL REFERENCES monitors(id) ON DELETE CASCADE,
    key                TEXT NOT NULL,
    check_id           TEXT REFERENCES checks(id) ON DELETE CASCADE,
    text               TEXT NOT NULL DEFAULT '',
    link               TEXT NOT NULL DEFAULT '',
    first_seen_at      BIGINT NOT NULL,
    last_seen_at       BIGINT NOT NULL,
    over_since         BIGINT,
    seen               INTEGER NOT NULL DEFAULT 0,
    muted_with_monitor BOOLEAN NOT NULL DEFAULT FALSE,
    PRIMARY KEY (monitor_id, key)
);
-- The delete that cascades from a check looks its rows up by check_id.
CREATE INDEX app_problems_check ON app_problems(check_id);
