-- The dedupe key is scoped to one account: two owners may queue the same key
-- for their own work. The index from 0001 was global on dedupe_key, so a
-- collision could rewrite another owner's job.
DROP INDEX IF EXISTS jobs_dedupe;

-- The global index made duplicates per owner impossible. A database that lost
-- it could still carry them: keep one job per owner and key (an open one
-- first, then the newest) and detach the rest instead of failing here.
UPDATE jobs SET dedupe_key = ''
WHERE dedupe_key <> '' AND id NOT IN (
    SELECT id FROM (
        SELECT id,
               ROW_NUMBER() OVER (
                   PARTITION BY owner_id, dedupe_key
                   ORDER BY (status IN ('pending', 'running')) DESC, created_at DESC, id DESC
               ) AS rn
        FROM jobs
        WHERE dedupe_key <> ''
    ) WHERE rn = 1
);

CREATE UNIQUE INDEX jobs_owner_dedupe ON jobs(owner_id, dedupe_key) WHERE dedupe_key <> '';
