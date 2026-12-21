-- The per-account AI quota counts an owner's jobs by kind and status (open
-- jobs) and by kind and creation time (rolling hour). Both counts run on every
-- AI request, so give each one an index instead of scanning the owner's rows.
CREATE INDEX jobs_owner_kind_status ON jobs(owner_id, kind, status);
CREATE INDEX jobs_owner_kind_created ON jobs(owner_id, kind, created_at);
