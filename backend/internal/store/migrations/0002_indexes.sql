-- Indexes and invariants added by the application layer. The schema is not
-- released yet, so this migration is allowed to tighten earlier tables.
-- Integrity: every statement is additive and idempotent for a fresh database.

-- A captured link is stored once per idea; a retried link-import job must not
-- create a second source row.
CREATE UNIQUE INDEX sources_idea_url ON sources(idea_id, url);

-- Public media is looked up by publication and asset; the primary key already
-- covers that, this index serves the red-status recheck per publication.
CREATE INDEX publication_assets_asset ON publication_assets(asset_id);
