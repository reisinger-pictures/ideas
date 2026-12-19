-- One asset per owner, idea and content hash. A retried upload resolves to
-- the existing row instead of creating a duplicate (see store.CreateAsset);
-- the red/yellow marks of the existing row are only ever raised.
CREATE UNIQUE INDEX assets_owner_idea_sha ON assets(owner_id, idea_id, sha256);
