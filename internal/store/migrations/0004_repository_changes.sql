ALTER TABLE repositories ADD COLUMN changes TEXT NOT NULL DEFAULT 'null';
ALTER TABLE repositories ADD COLUMN token_enc TEXT NOT NULL DEFAULT '';

CREATE TABLE repository_changes (
    id TEXT PRIMARY KEY REFERENCES tool_calls(id) ON DELETE CASCADE,
    repository_id TEXT NOT NULL,
    address TEXT NOT NULL,
    incident_id TEXT NOT NULL,
    state TEXT NOT NULL,
    details TEXT NOT NULL,
    patch_enc TEXT NOT NULL,
    next_poll BIGINT NOT NULL DEFAULT 0,
    revision BIGINT NOT NULL DEFAULT 0
);
-- By address, because the same repository can be connected twice, or again under a new ID.
CREATE UNIQUE INDEX one_live_change ON repository_changes(address)
    WHERE state IN ('waiting','starting','running');
CREATE INDEX changes_by_incident ON repository_changes(incident_id,id);
