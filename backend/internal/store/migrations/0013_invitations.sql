-- Personal selections belong to one invited recipient, never to the bare
-- share link: a forwarded link must not merge two guests' decisions.
CREATE TABLE share_recipients (
    id             TEXT PRIMARY KEY,
    publication_id TEXT NOT NULL REFERENCES publications(id) ON DELETE CASCADE,
    -- Owner-supplied label of the invited person. It is not an access check:
    -- the unguessable invitation token is.
    email          TEXT NOT NULL DEFAULT '',
    name           TEXT NOT NULL DEFAULT '',
    -- Only a hash of the invitation token is stored, like the share token.
    token_hash     TEXT NOT NULL UNIQUE,
    created_at     TEXT NOT NULL,
    revoked_at     TEXT
);
CREATE INDEX share_recipients_publication ON share_recipients(publication_id);

-- The old selections table was keyed by share link only and had no reader or
-- writer in the app, so it holds no guest data. Rebuild it around the invited
-- recipient: two guests on one stand keep separate rows, and a selection can
-- never move to another stand because the recipient belongs to one
-- publication.
CREATE TABLE selections_v2 (
    id           TEXT PRIMARY KEY,
    recipient_id TEXT NOT NULL REFERENCES share_recipients(id) ON DELETE CASCADE,
    asset_id     TEXT NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
    favorite     INTEGER NOT NULL DEFAULT 0,
    note         TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL,
    updated_at   TEXT NOT NULL,
    UNIQUE (recipient_id, asset_id)
);

DROP TABLE selections;

ALTER TABLE selections_v2 RENAME TO selections;
