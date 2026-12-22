-- Offline collections bundle one explicit local import (for example a ZIP
-- archive of photos) so the owner can review and delete it as a whole. Every
-- collection belongs to exactly one owner and one idea; its members are the
-- assets the import created. Deleting a collection removes the memberships and
-- every member file that nothing else references (see api.deleteCollection).

CREATE TABLE collections (
    id         TEXT PRIMARY KEY,
    owner_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    idea_id    TEXT NOT NULL REFERENCES ideas(id) ON DELETE CASCADE,
    name       TEXT NOT NULL,
    created_at TEXT NOT NULL
);
CREATE INDEX collections_owner_idea ON collections(owner_id, idea_id);

CREATE TABLE collection_assets (
    collection_id TEXT NOT NULL REFERENCES collections(id) ON DELETE CASCADE,
    asset_id      TEXT NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
    created_at    TEXT NOT NULL,
    PRIMARY KEY (collection_id, asset_id)
);
CREATE INDEX collection_assets_asset ON collection_assets(asset_id);
