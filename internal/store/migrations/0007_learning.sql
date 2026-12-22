CREATE TABLE experience (
    component_id TEXT NOT NULL REFERENCES components(id) ON DELETE CASCADE,
    version INTEGER NOT NULL,
    document TEXT NOT NULL,
    PRIMARY KEY (component_id, version)
);
CREATE TABLE lessons (
    incident_id TEXT NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
    opening BIGINT NOT NULL,
    result TEXT NOT NULL,
    claim TEXT NOT NULL DEFAULT '',
    claimed_until BIGINT, -- null once the review is over
    tries INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (incident_id, opening)
);
ALTER TABLE tool_calls ADD COLUMN outcome TEXT NOT NULL DEFAULT '';
ALTER TABLE questions ADD COLUMN quiet BOOLEAN NOT NULL DEFAULT FALSE;
INSERT INTO lessons (incident_id,opening,result) SELECT id,active_since,'' FROM incidents WHERE status='resolved';

-- What each check of an incident reported from when it joined, however short it lasted. A check
-- that's muted, corrected, deleted or no longer watched is unknown: nobody knows if anything
-- recovered. These rows outlive the check, and have the runner it was about at the time.
CREATE TABLE incident_check_states (
    incident_id TEXT NOT NULL REFERENCES incidents(id) ON DELETE CASCADE,
    check_id TEXT NOT NULL,
    at BIGINT NOT NULL,
    state TEXT NOT NULL,
    runner_id TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (incident_id,check_id,at)
);
-- A check that is still fine since it left has recovered. Of the others, nothing says so.
INSERT INTO incident_check_states (incident_id,check_id,at,state) SELECT incident_id,check_id,joined_at,'firing' FROM incident_checks;
INSERT INTO incident_check_states (incident_id,check_id,at,state) SELECT i.incident_id,i.check_id,c.state_since,'ok' FROM incident_checks i JOIN checks c ON c.id=i.check_id
 WHERE c.state='ok' AND c.state_since>i.joined_at AND c.state_since<=i.cleared_at;
-- One that has changed before anything looked at it is still in the incident.
INSERT INTO incident_check_states (incident_id,check_id,at,state) SELECT i.incident_id,i.check_id,c.state_since,c.state FROM incident_checks i JOIN checks c ON c.id=i.check_id AND c.incident_id=i.incident_id
 WHERE c.state<>'firing' AND c.state_since>i.joined_at AND i.cleared_at IS NULL;
INSERT INTO incident_check_states (incident_id,check_id,at,state) SELECT incident_id,check_id,cleared_at,'unknown' FROM incident_checks i
 WHERE cleared_at>joined_at AND NOT EXISTS (SELECT 1 FROM incident_check_states s WHERE s.incident_id=i.incident_id AND s.check_id=i.check_id AND s.state='ok');
UPDATE incident_check_states SET runner_id=COALESCE((SELECT p.runner_id FROM incident_checks i JOIN components p ON p.id=i.counted_component
 WHERE i.incident_id=incident_check_states.incident_id AND i.check_id=incident_check_states.check_id),'');
-- The page delivery that carries a quiet question. It counts until that has failed.
ALTER TABLE questions ADD COLUMN mentioned_in TEXT NOT NULL DEFAULT '';
