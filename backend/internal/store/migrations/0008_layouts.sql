-- Per-account collection layout, one row per screen class. The settings stay
-- a small JSON document (view and tile size today), so a new switch needs no
-- migration; the API validates the values before they are written.
CREATE TABLE layouts (
    owner_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    screen     TEXT NOT NULL,
    settings   TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (owner_id, screen)
);
