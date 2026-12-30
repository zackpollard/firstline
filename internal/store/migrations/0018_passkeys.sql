-- The keys that people sign in with. Each belongs to one host name, which is no longer Firstline's after
-- it changed. The credential is what browsers know a key by, and the public key is no secret. Both are
-- base64url.
CREATE TABLE passkeys (
    id            TEXT PRIMARY KEY,
    user_id       TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    credential    TEXT NOT NULL UNIQUE,
    public_key    TEXT NOT NULL,
    domain        TEXT NOT NULL,
    name          TEXT NOT NULL,
    synced        BOOLEAN NOT NULL,
    created_at    BIGINT NOT NULL,
    last_used_at  BIGINT,
    phone_used_at BIGINT
);
CREATE INDEX passkeys_user ON passkeys(user_id);

-- What somebody who's signed in was asked to sign, until they do or it's too late. input is a hash of the
-- request that led to it, where the statement doesn't say all that's in there.
CREATE TABLE passkey_requests (
    id         TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    session_id TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    statement  TEXT NOT NULL,
    input      TEXT NOT NULL DEFAULT '',
    expires_at BIGINT NOT NULL
);
CREATE INDEX passkey_requests_session ON passkey_requests(session_id);

-- What people have to hear about their own account, such as a new passkey. It's written along with the
-- change, and sent right after.
CREATE TABLE account_notices (
    id         TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    title      TEXT NOT NULL,
    body       TEXT NOT NULL,
    created_at BIGINT NOT NULL,
    sent_at    BIGINT
);
CREATE INDEX account_notices_user ON account_notices(user_id);
