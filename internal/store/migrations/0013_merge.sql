ALTER TABLE incidents ADD COLUMN merged_into TEXT REFERENCES incidents(id);
CREATE INDEX incidents_merged_into ON incidents(merged_into);
ALTER TABLE incident_checks ADD COLUMN merged_from TEXT REFERENCES incidents(id);
