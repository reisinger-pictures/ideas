-- Candidate images of a captured link, shown to the owner for selection
-- before any of them becomes an asset. The bytes live in the row, so a
-- discarded candidate leaves nothing behind on disk.
CREATE TABLE link_candidates (
    id         TEXT PRIMARY KEY,
    owner_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    idea_id    TEXT NOT NULL REFERENCES ideas(id) ON DELETE CASCADE,
    source_id  TEXT NOT NULL REFERENCES sources(id) ON DELETE CASCADE,
    url        TEXT NOT NULL,
    bytes      INTEGER NOT NULL,
    width      INTEGER NOT NULL DEFAULT 0,
    height     INTEGER NOT NULL DEFAULT 0,
    -- The fetched original (kept for the later asset import) and the cleaned,
    -- metadata-free JPEG preview that the picker shows.
    data       BLOB NOT NULL,
    preview    BLOB NOT NULL,
    created_at TEXT NOT NULL,
    UNIQUE (source_id, url)
);
CREATE INDEX link_candidates_idea ON link_candidates(idea_id);

-- The visible state of a link fetch, so the app can show progress and an
-- error with retry without reading the job queue.
ALTER TABLE sources ADD COLUMN status TEXT NOT NULL DEFAULT '';
ALTER TABLE sources ADD COLUMN error TEXT NOT NULL DEFAULT '';
