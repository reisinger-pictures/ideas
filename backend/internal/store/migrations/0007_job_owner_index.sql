-- The fair claim counts running jobs per owner; this index keeps that count
-- cheap as the job table grows.
CREATE INDEX jobs_owner_running ON jobs(owner_id, status);
