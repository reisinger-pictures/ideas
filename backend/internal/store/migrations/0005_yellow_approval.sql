-- Yellow marked assets are shared only after the owner looked at the cleaned,
-- metadata-free preview and approved it explicitly. Red stays a hard block and
-- never becomes shareable through this flag.
ALTER TABLE assets ADD COLUMN yellow_approved INTEGER NOT NULL DEFAULT 0;
