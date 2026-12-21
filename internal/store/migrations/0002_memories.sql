CREATE TABLE memories (
    id TEXT PRIMARY KEY,
    title TEXT NOT NULL,
    title_key TEXT NOT NULL,
    body TEXT NOT NULL,
    kind TEXT NOT NULL,
    components TEXT NOT NULL,
    status TEXT NOT NULL,
    author TEXT NOT NULL,
    author_name TEXT NOT NULL,
    written_at BIGINT NOT NULL,
    incident_id TEXT REFERENCES incidents(id) ON DELETE SET NULL,
    confirmed_by TEXT,
    confirmed_at BIGINT,
    created_at BIGINT NOT NULL,
    updated_at BIGINT NOT NULL,
    last_used_at BIGINT,
    use_count BIGINT NOT NULL DEFAULT 0,
    version BIGINT NOT NULL
);
CREATE UNIQUE INDEX active_memory_title ON memories(title_key) WHERE status <> 'retired';
CREATE INDEX memory_creations ON audit(actor_id, action) WHERE action = 'memory.create';

CREATE TABLE memory_links (
    from_id TEXT NOT NULL REFERENCES memories(id) ON DELETE CASCADE,
    relation TEXT NOT NULL,
    memory_id TEXT REFERENCES memories(id) ON DELETE CASCADE,
    incident_id TEXT REFERENCES incidents(id) ON DELETE CASCADE,
    runbook_id TEXT REFERENCES runbooks(id) ON DELETE CASCADE,
    CHECK ((memory_id IS NOT NULL AND incident_id IS NULL AND runbook_id IS NULL)
        OR (memory_id IS NULL AND incident_id IS NOT NULL AND runbook_id IS NULL)
        OR (memory_id IS NULL AND incident_id IS NULL AND runbook_id IS NOT NULL)),
    UNIQUE (from_id, relation, memory_id),
    UNIQUE (from_id, relation, incident_id),
    UNIQUE (from_id, relation, runbook_id)
);
CREATE INDEX memory_backlinks ON memory_links(memory_id);
CREATE INDEX memory_incidents ON memory_links(incident_id);

ALTER TABLE responder_messages ADD COLUMN memory_ids TEXT NOT NULL DEFAULT '[]';
