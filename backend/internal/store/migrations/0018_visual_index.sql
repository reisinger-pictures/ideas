-- Perceptual fingerprints of image assets and the media index used by
-- similarity search and duplicate suggestions. The index only ever holds
-- media that may be processed: a red mark blocks it forever, a yellow mark
-- until the owner approved the anonymized preview. Queries still join the
-- assets row and re-check the marks, so a stale index row can never leak a
-- blocked image.
ALTER TABLE assets ADD COLUMN fingerprint TEXT NOT NULL DEFAULT '';
CREATE INDEX assets_owner_fingerprint ON assets(owner_id, fingerprint) WHERE fingerprint <> '';

CREATE TABLE visual_index (
    asset_id    TEXT PRIMARY KEY REFERENCES assets(id) ON DELETE CASCADE,
    owner_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    idea_id     TEXT NOT NULL REFERENCES ideas(id) ON DELETE CASCADE,
    fingerprint TEXT NOT NULL,
    indexed_at  TEXT NOT NULL
);
CREATE INDEX visual_index_owner ON visual_index(owner_id, idea_id);
CREATE INDEX visual_index_owner_fingerprint ON visual_index(owner_id, fingerprint);
