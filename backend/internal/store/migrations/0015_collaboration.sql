-- F06 collaboration: an explicit grant carries a capability, and granted
-- accounts can discuss an idea in idea comments. A person link stays a
-- private note: it is never consulted for access.

ALTER TABLE idea_grants ADD COLUMN capability TEXT NOT NULL DEFAULT 'read'
    CHECK (capability IN ('read', 'comment', 'edit'));

CREATE TABLE idea_comments (
    id         TEXT PRIMARY KEY,
    idea_id    TEXT NOT NULL REFERENCES ideas(id) ON DELETE CASCADE,
    author_id  TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    body       TEXT NOT NULL,
    created_at TEXT NOT NULL
);
CREATE INDEX idea_comments_idea ON idea_comments(idea_id, created_at);
