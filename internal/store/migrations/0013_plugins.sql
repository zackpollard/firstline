-- A plugin is one file that somebody installed. grant_enc is sealed. It holds the file's digest
-- and what was agreed to, so a file that was changed in here is noticed.
CREATE TABLE plugins (
    id               TEXT PRIMARY KEY,
    version          TEXT NOT NULL,
    sha256           TEXT NOT NULL,
    file             TEXT NOT NULL,
    grant_enc        TEXT NOT NULL,
    origin           TEXT NOT NULL,
    before_file      TEXT NOT NULL DEFAULT '',
    before_grant_enc TEXT NOT NULL DEFAULT '',
    enabled          BOOLEAN NOT NULL DEFAULT TRUE,
    managed          BOOLEAN NOT NULL DEFAULT FALSE,
    created_at       BIGINT NOT NULL,
    updated_at       BIGINT NOT NULL
);

-- What was copied from its content. The digests are of the copy as it was made, and of the item
-- in the file that it was made from or last compared with. previous is for going back.
CREATE TABLE plugin_items (
    plugin_id     TEXT NOT NULL REFERENCES plugins(id) ON DELETE CASCADE,
    kind          TEXT NOT NULL,
    name          TEXT NOT NULL,
    item_id       TEXT NOT NULL,
    sha256        TEXT NOT NULL,
    source_sha256 TEXT NOT NULL,
    previous      TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (plugin_id, kind, name)
);
CREATE UNIQUE INDEX plugin_items_item ON plugin_items(kind, item_id);

-- A runbook from a plugin, which the responder doesn't see until a person takes it over.
ALTER TABLE runbooks ADD COLUMN draft BOOLEAN NOT NULL DEFAULT FALSE;
