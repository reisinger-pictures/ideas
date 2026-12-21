-- Provenance of a collection membership: only an asset that the import itself
-- created may be dropped together with its collection. A reused upload or an
-- asset that joined the collection later stays, even when this is its only
-- collection (see api.deleteCollection). Existing rows keep the safe default
-- 0: an upgrade never deletes a file it cannot attribute to one import.
ALTER TABLE collection_assets ADD COLUMN imported INTEGER NOT NULL DEFAULT 0;
