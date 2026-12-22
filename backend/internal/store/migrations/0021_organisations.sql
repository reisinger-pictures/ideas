-- Organisations group accounts for shared branding. A user belongs to at most
-- one organisation; without one every branding value falls back to empty and
-- the guest page and PDF keep their neutral defaults.
CREATE TABLE organisations (
    id         TEXT PRIMARY KEY,
    name       TEXT NOT NULL DEFAULT '',
    branding   TEXT NOT NULL DEFAULT '{}',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

ALTER TABLE users ADD COLUMN organisation_id TEXT REFERENCES organisations(id) ON DELETE SET NULL;
CREATE INDEX users_organisation ON users(organisation_id);
