-- Jobs belong to the idea they work on, so deleting an idea removes its
-- queued and running jobs instead of leaving retries that only hit a missing
-- row. SQLite cannot add a foreign key to an existing table: rebuild it, copy
-- the rows and restore the indexes of 0001, 0007 and 0009 afterwards.

CREATE TABLE jobs_new (
    id           TEXT PRIMARY KEY,
    owner_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    idea_id      TEXT REFERENCES ideas(id) ON DELETE CASCADE,
    kind         TEXT NOT NULL,
    dedupe_key   TEXT NOT NULL DEFAULT '',
    payload      TEXT NOT NULL,
    status       TEXT NOT NULL DEFAULT 'pending'
                 CHECK (status IN ('pending', 'running', 'done', 'failed')),
    attempts     INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 3,
    run_after    TEXT NOT NULL,
    lease_until  TEXT,
    last_error   TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL,
    updated_at   TEXT NOT NULL
);

-- Existing rows carry their idea in the JSON payload. Bind them only when the
-- idea still exists and belongs to the job's owner; a deleted or foreign idea
-- stays NULL instead of blocking the copy with a foreign key violation.
INSERT INTO jobs_new (id, owner_id, idea_id, kind, dedupe_key, payload, status,
                      attempts, max_attempts, run_after, lease_until, last_error,
                      created_at, updated_at)
SELECT id,
       owner_id,
       CASE WHEN json_valid(payload) THEN
           (SELECT i.id FROM ideas i
            WHERE i.id = json_extract(payload, '$.idea_id')
              AND i.owner_id = jobs.owner_id)
       END,
       kind, dedupe_key, payload, status, attempts, max_attempts, run_after,
       lease_until, last_error, created_at, updated_at
FROM jobs;

DROP TABLE jobs;
ALTER TABLE jobs_new RENAME TO jobs;

-- A job whose idea is gone (or never belonged to its owner) can never
-- succeed: stop it instead of retrying forever. Its old updated_at stays, so
-- the retention removes it soon after the upgrade.
UPDATE jobs SET status = 'failed', lease_until = NULL, last_error = 'idea deleted'
WHERE idea_id IS NULL AND status IN ('pending', 'running')
  AND json_valid(payload)
  AND COALESCE(json_extract(payload, '$.idea_id'), '') <> '';

CREATE INDEX jobs_ready ON jobs(status, run_after);
CREATE INDEX jobs_owner_running ON jobs(owner_id, status);
CREATE UNIQUE INDEX jobs_owner_dedupe ON jobs(owner_id, dedupe_key) WHERE dedupe_key <> '';
-- The cascade from ideas looks the jobs up by idea_id; SQLite does not index
-- child key columns on its own.
CREATE INDEX jobs_idea ON jobs(idea_id);
