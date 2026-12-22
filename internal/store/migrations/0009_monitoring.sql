ALTER TABLE monitors ADD COLUMN slug TEXT;
CREATE UNIQUE INDEX monitors_slug_key ON monitors(slug);
-- No reference: when the runner is gone, the monitor has to say so instead of running from here.
ALTER TABLE monitors ADD COLUMN runner_id TEXT;
-- The deadline that was put off because the runner's connection was down.
ALTER TABLE monitors ADD COLUMN cut_off_at BIGINT;
-- Since when nobody could look at its address, and how much of that its runner was away. The first
-- minute of each absence isn't in there.
ALTER TABLE monitors ADD COLUMN unchecked_since BIGINT;
ALTER TABLE monitors ADD COLUMN away_ms BIGINT NOT NULL DEFAULT 0;
-- What it's called in the tool it came from, while it runs beside that. That tool's source has
-- no check for it before its first alert, so this can't refer to one.
ALTER TABLE monitors ADD COLUMN compared_with TEXT;
-- A runner's last absence.
ALTER TABLE runners ADD COLUMN gap_from BIGINT;
ALTER TABLE runners ADD COLUMN gap_until BIGINT;

-- What a job reported. One that only said that it's done has no start, and a note has neither
-- a start nor a result.
CREATE TABLE monitor_runs (
    id         {{serial}},
    monitor_id TEXT NOT NULL REFERENCES monitors(id) ON DELETE CASCADE,
    rid        TEXT NOT NULL DEFAULT '',
    state      TEXT NOT NULL,
    started_at BIGINT,
    ended_at   BIGINT,
    exit_code  INTEGER,
    output     TEXT NOT NULL DEFAULT ''
);
CREATE INDEX monitor_runs_monitor ON monitor_runs(monitor_id, id);
CREATE INDEX monitor_runs_running ON monitor_runs(started_at) WHERE state = 'running';

-- The times are of the probes that worked.
CREATE TABLE monitor_hours (
    monitor_id TEXT NOT NULL REFERENCES monitors(id) ON DELETE CASCADE,
    hour       BIGINT NOT NULL,
    runs       BIGINT NOT NULL,
    failures   BIGINT NOT NULL,
    low_ms     BIGINT,
    high_ms    BIGINT,
    total_ms   BIGINT NOT NULL,
    PRIMARY KEY (monitor_id, hour)
);

-- A job with a short grace that sends its start could fire for taking as long as it always has.
UPDATE monitors SET config = '{"ignoreUnfinished":true' || CASE WHEN config = '{}' THEN '}' ELSE ',' || SUBSTR(config, 2) END WHERE kind = 'heartbeat';
