-- What a plugin's code did when that's worth reading: it stopped with a mistake, or wrote something down.
-- text_enc is sealed, because the code can write down whatever it was told.
CREATE TABLE plugin_runs (
    id        {{serial}},
    plugin_id TEXT NOT NULL REFERENCES plugins(id) ON DELETE CASCADE,
    version   TEXT NOT NULL,
    sha256    TEXT NOT NULL,
    kind      TEXT NOT NULL,
    function  TEXT NOT NULL,
    crashed   BOOLEAN NOT NULL,
    text_enc  TEXT NOT NULL,
    at        BIGINT NOT NULL
);
CREATE INDEX plugin_runs_plugin ON plugin_runs(plugin_id, id);

-- What was agreed to for a plugin that was removed while something still used it. The very same file can open
-- its logins again.
CREATE TABLE plugins_removed (
    plugin_id  TEXT NOT NULL,
    sha256     TEXT NOT NULL,
    version    TEXT NOT NULL,
    grant_enc  TEXT NOT NULL,
    removed_at BIGINT NOT NULL,
    PRIMARY KEY (plugin_id, sha256)
);

-- Whether this replica can lock a plugin's process.
ALTER TABLE replicas ADD COLUMN cannot_lock BOOLEAN NOT NULL DEFAULT FALSE;
