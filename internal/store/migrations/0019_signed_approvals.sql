-- Whether this person confirms with a passkey before anything acts for them. It has a migration of its
-- own so that a version that never asks refuses this database.
ALTER TABLE users ADD COLUMN signs_approvals BOOLEAN NOT NULL DEFAULT FALSE;
