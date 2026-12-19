-- Initial schema of Ideas. Every private object belongs to exactly one owner;
-- access checks always start from that column. Timestamps are RFC 3339 UTC
-- strings written by the application.

CREATE TABLE IF NOT EXISTS schema_migrations (
    version    TEXT PRIMARY KEY,
    applied_at TEXT NOT NULL
);

CREATE TABLE users (
    id           TEXT PRIMARY KEY,
    issuer       TEXT NOT NULL,
    subject      TEXT NOT NULL,
    email        TEXT NOT NULL DEFAULT '',
    display_name TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL,
    UNIQUE (issuer, subject)
);

CREATE TABLE ideas (
    id         TEXT PRIMARY KEY,
    owner_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    title      TEXT NOT NULL DEFAULT '',
    body       TEXT NOT NULL DEFAULT '',
    status     TEXT NOT NULL DEFAULT 'inbox'
               CHECK (status IN ('inbox', 'developed', 'planned', 'done', 'paused', 'dropped')),
    favorite   INTEGER NOT NULL DEFAULT 0,
    archived   INTEGER NOT NULL DEFAULT 0,
    -- Client-generated idempotency key: a retried capture creates one idea.
    client_id  TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX ideas_owner_updated ON ideas(owner_id, updated_at DESC);
CREATE UNIQUE INDEX ideas_client_id ON ideas(owner_id, client_id) WHERE client_id <> '';

CREATE TABLE idea_revisions (
    id         TEXT PRIMARY KEY,
    idea_id    TEXT NOT NULL REFERENCES ideas(id) ON DELETE CASCADE,
    revision   INTEGER NOT NULL,
    title      TEXT NOT NULL,
    body       TEXT NOT NULL,
    created_by TEXT NOT NULL REFERENCES users(id),
    created_at TEXT NOT NULL,
    UNIQUE (idea_id, revision)
);

CREATE TABLE assets (
    id            TEXT PRIMARY KEY,
    owner_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    idea_id       TEXT NOT NULL REFERENCES ideas(id) ON DELETE CASCADE,
    kind          TEXT NOT NULL CHECK (kind IN ('image', 'audio', 'file')),
    original_name TEXT NOT NULL,
    stored_name   TEXT NOT NULL,
    mime          TEXT NOT NULL,
    bytes         INTEGER NOT NULL,
    width         INTEGER NOT NULL DEFAULT 0,
    height        INTEGER NOT NULL DEFAULT 0,
    sha256        TEXT NOT NULL,
    -- red: never shared, never sent to AI, never exported.
    -- yellow: may be shared only with an anonymized preview.
    red           INTEGER NOT NULL DEFAULT 0,
    yellow        INTEGER NOT NULL DEFAULT 0,
    created_at    TEXT NOT NULL
);
CREATE INDEX assets_idea ON assets(idea_id);

CREATE TABLE idea_assets (
    idea_id        TEXT NOT NULL REFERENCES ideas(id) ON DELETE CASCADE,
    asset_id       TEXT NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
    raw_comment    TEXT NOT NULL DEFAULT '',
    comment_take   TEXT NOT NULL DEFAULT '',
    comment_change TEXT NOT NULL DEFAULT '',
    comment_avoid  TEXT NOT NULL DEFAULT '',
    created_at     TEXT NOT NULL,
    PRIMARY KEY (idea_id, asset_id)
);

CREATE TABLE sources (
    id         TEXT PRIMARY KEY,
    idea_id    TEXT NOT NULL REFERENCES ideas(id) ON DELETE CASCADE,
    url        TEXT NOT NULL,
    title      TEXT NOT NULL DEFAULT '',
    fetched_at TEXT
);

CREATE TABLE tags (
    id       TEXT PRIMARY KEY,
    owner_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name     TEXT NOT NULL,
    UNIQUE (owner_id, name)
);

CREATE TABLE idea_tags (
    idea_id TEXT NOT NULL REFERENCES ideas(id) ON DELETE CASCADE,
    tag_id  TEXT NOT NULL REFERENCES tags(id) ON DELETE CASCADE,
    PRIMARY KEY (idea_id, tag_id)
);

-- A private note about a person. It never grants access.
CREATE TABLE person_links (
    id         TEXT PRIMARY KEY,
    idea_id    TEXT NOT NULL REFERENCES ideas(id) ON DELETE CASCADE,
    owner_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    note       TEXT NOT NULL,
    created_at TEXT NOT NULL
);

-- Explicit read grants for named SSO accounts.
CREATE TABLE idea_grants (
    id              TEXT PRIMARY KEY,
    idea_id         TEXT NOT NULL REFERENCES ideas(id) ON DELETE CASCADE,
    grantee_user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at      TEXT NOT NULL,
    revoked_at      TEXT,
    UNIQUE (idea_id, grantee_user_id)
);

CREATE TABLE boards (
    id         TEXT PRIMARY KEY,
    owner_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    idea_id    TEXT REFERENCES ideas(id) ON DELETE SET NULL,
    title      TEXT NOT NULL,
    template   TEXT NOT NULL DEFAULT 'hero',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);

CREATE TABLE sections (
    id       TEXT PRIMARY KEY,
    board_id TEXT NOT NULL REFERENCES boards(id) ON DELETE CASCADE,
    position INTEGER NOT NULL,
    title    TEXT NOT NULL,
    kind     TEXT NOT NULL DEFAULT 'gallery'
);

CREATE TABLE blocks (
    id         TEXT PRIMARY KEY,
    section_id TEXT NOT NULL REFERENCES sections(id) ON DELETE CASCADE,
    position   INTEGER NOT NULL,
    kind       TEXT NOT NULL CHECK (kind IN ('image', 'text')),
    asset_id   TEXT REFERENCES assets(id) ON DELETE SET NULL,
    idea_id    TEXT REFERENCES ideas(id) ON DELETE SET NULL,
    text       TEXT NOT NULL DEFAULT '',
    pinned     INTEGER NOT NULL DEFAULT 0
);

-- An immutable snapshot of a board as approved for sharing.
CREATE TABLE publications (
    id            TEXT PRIMARY KEY,
    board_id      TEXT NOT NULL REFERENCES boards(id) ON DELETE CASCADE,
    owner_id      TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    snapshot      TEXT NOT NULL,
    password_hash TEXT NOT NULL DEFAULT '',
    expires_at    TEXT,
    revoked_at    TEXT,
    created_at    TEXT NOT NULL
);

CREATE TABLE publication_assets (
    publication_id  TEXT NOT NULL REFERENCES publications(id) ON DELETE CASCADE,
    asset_id        TEXT NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
    derivative_name TEXT NOT NULL,
    PRIMARY KEY (publication_id, asset_id)
);

-- Only a hash of the share token is stored; the token exists in the link.
CREATE TABLE share_links (
    id             TEXT PRIMARY KEY,
    publication_id TEXT NOT NULL REFERENCES publications(id) ON DELETE CASCADE,
    token_hash     TEXT NOT NULL UNIQUE,
    created_at     TEXT NOT NULL,
    revoked_at     TEXT
);
CREATE INDEX share_links_publication ON share_links(publication_id);

CREATE TABLE selections (
    id           TEXT PRIMARY KEY,
    share_link_id TEXT NOT NULL REFERENCES share_links(id) ON DELETE CASCADE,
    asset_id     TEXT NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
    favorite     INTEGER NOT NULL DEFAULT 0,
    note         TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL,
    UNIQUE (share_link_id, asset_id)
);

-- Persistent, idempotent background work with leases and bounded retries.
CREATE TABLE jobs (
    id           TEXT PRIMARY KEY,
    owner_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind         TEXT NOT NULL,
    dedupe_key   TEXT NOT NULL DEFAULT '',
    payload      TEXT NOT NULL,
    status       TEXT NOT NULL DEFAULT 'pending'
                 CHECK (status IN ('pending', 'running', 'done', 'failed')),
    attempts     INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 3,
    run_after    TEXT NOT NULL,
    lease_until  TEXT,
    last_error   TEXT NOT NULL DEFAULT '',
    created_at   TEXT NOT NULL,
    updated_at   TEXT NOT NULL
);
CREATE INDEX jobs_ready ON jobs(status, run_after);
CREATE UNIQUE INDEX jobs_dedupe ON jobs(dedupe_key) WHERE dedupe_key <> '';

-- AI output is bound to the idea revision it was produced from; a stale
-- revision is never applied over a newer edit.
CREATE TABLE ai_results (
    id         TEXT PRIMARY KEY,
    idea_id    TEXT NOT NULL REFERENCES ideas(id) ON DELETE CASCADE,
    revision   INTEGER NOT NULL,
    kind       TEXT NOT NULL,
    content    TEXT NOT NULL,
    created_at TEXT NOT NULL
);
CREATE INDEX ai_results_idea ON ai_results(idea_id, created_at DESC);

CREATE TABLE sessions (
    id         TEXT PRIMARY KEY,
    user_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    csrf       TEXT NOT NULL,
    expires_at TEXT NOT NULL,
    created_at TEXT NOT NULL
);

-- Full-text index over the searchable idea text (title, body, comments,
-- transcripts). The application keeps it in sync; queries always join back to
-- ideas and re-check the owner.
CREATE VIRTUAL TABLE idea_search USING fts5(idea_id UNINDEXED, text, tokenize = 'unicode61');
