-- Left empty. Reading a row works out what that means, as it must for rows that an earlier version writes during the upgrade.
ALTER TABLE incident_components ADD COLUMN outage_ended_at BIGINT;
