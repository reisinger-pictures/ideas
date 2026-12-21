-- A job result is identified by idea, revision and kind: a retried job must
-- update its row instead of stacking a second one. Older databases had no
-- constraint, so overlapping writes could leave duplicates. Keep the newest
-- row of each group (the API lists results newest first and a retry replaces
-- the old content) and delete only the older duplicates.
DELETE FROM ai_results
WHERE rowid IN (
    SELECT rowid FROM (
        SELECT rowid,
               ROW_NUMBER() OVER (
                   PARTITION BY idea_id, revision, kind
                   ORDER BY created_at DESC, rowid DESC
               ) AS rn
        FROM ai_results
    ) WHERE rn > 1
);

CREATE UNIQUE INDEX ai_results_idea_revision_kind ON ai_results(idea_id, revision, kind);
