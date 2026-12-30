-- When the person last proved who they are, and not only came back. Nothing renews it. Unknown for a
-- sign-in from before, and for one that an older version makes during an update.
ALTER TABLE sessions ADD COLUMN signed_in_at BIGINT NOT NULL DEFAULT 0;
