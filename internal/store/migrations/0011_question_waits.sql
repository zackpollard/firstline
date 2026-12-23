-- When somebody is paged for a question from the middle of a fix, unless every check has recovered
-- by then. Empty once that's decided, and for a question that didn't have to wait.
ALTER TABLE questions ADD COLUMN page_at BIGINT;
