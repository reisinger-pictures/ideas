-- The moodboard editor mixes block kinds and switches how a block is shown.
-- A gallery block keeps its pictures as a JSON array of asset ids, so one
-- ordered block list still holds every kind. The table is rebuilt because
-- SQLite cannot widen a CHECK constraint in place.
CREATE TABLE blocks_new (
    id         TEXT PRIMARY KEY,
    section_id TEXT NOT NULL REFERENCES sections(id) ON DELETE CASCADE,
    position   INTEGER NOT NULL,
    kind       TEXT NOT NULL CHECK (kind IN ('image', 'text', 'gallery', 'link')),
    asset_id   TEXT REFERENCES assets(id) ON DELETE SET NULL,
    idea_id    TEXT REFERENCES ideas(id) ON DELETE SET NULL,
    text       TEXT NOT NULL DEFAULT '',
    pinned     INTEGER NOT NULL DEFAULT 0,
    -- How the block is shown: '' (auto), 'single', 'gallery' or 'text'.
    display    TEXT NOT NULL DEFAULT '',
    -- JSON array of asset ids for a gallery block; '' when empty.
    asset_ids  TEXT NOT NULL DEFAULT ''
);
INSERT INTO blocks_new (id, section_id, position, kind, asset_id, idea_id, text, pinned)
    SELECT id, section_id, position, kind, asset_id, idea_id, text, pinned FROM blocks;
DROP TABLE blocks;
ALTER TABLE blocks_new RENAME TO blocks;
