CREATE TABLE repositories (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL UNIQUE,
    url TEXT NOT NULL,
    branch TEXT NOT NULL,
    description TEXT NOT NULL,
    credential_enc TEXT NOT NULL,
    hidden TEXT NOT NULL,
    managed BOOLEAN NOT NULL DEFAULT FALSE
);
