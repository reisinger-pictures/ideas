-- F07 portal and follow-up processes (#25): private idea context (shootings,
-- finished images) and the audited handoff to a follow-up target.
--
-- Every private table hangs on owner_id or on an idea that does; queries always
-- start from the owner. A handoff keeps the asset id without a foreign key, so
-- a later asset delete cannot hide that the material is gone: the delivery
-- check treats a missing asset as blocked, exactly like a red mark.

CREATE TABLE shootings (
    id         TEXT PRIMARY KEY,
    owner_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    title      TEXT NOT NULL,
    -- Free-form day of the shooting (YYYY-MM-DD), empty when unknown.
    shot_on    TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX shootings_owner ON shootings(owner_id, created_at DESC);

-- A private link idea <-> shooting. Both rows must belong to the same owner;
-- the queries enforce it, the link itself grants nobody access.
CREATE TABLE idea_shootings (
    idea_id     TEXT NOT NULL REFERENCES ideas(id) ON DELETE CASCADE,
    shooting_id TEXT NOT NULL REFERENCES shootings(id) ON DELETE CASCADE,
    created_at  TEXT NOT NULL,
    PRIMARY KEY (idea_id, shooting_id)
);

-- The "finished" images of an idea: the material the owner would hand to a
-- follow-up process. Private like the idea; readers never see it.
CREATE TABLE idea_finished_assets (
    idea_id    TEXT NOT NULL REFERENCES ideas(id) ON DELETE CASCADE,
    asset_id   TEXT NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
    created_at TEXT NOT NULL,
    PRIMARY KEY (idea_id, asset_id)
);

-- One handoff to selection, website or the Instagram planner. The row is the
-- audit trail: the owner check and the red/yellow check ran when it was
-- prepared and run again before it is delivered.
CREATE TABLE handoffs (
    id         TEXT PRIMARY KEY,
    owner_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    idea_id    TEXT NOT NULL REFERENCES ideas(id) ON DELETE CASCADE,
    target     TEXT NOT NULL CHECK (target IN ('selection', 'website', 'instagram')),
    status     TEXT NOT NULL DEFAULT 'prepared'
               CHECK (status IN ('prepared', 'delivered', 'rejected')),
    reason     TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL
);
CREATE INDEX handoffs_owner_idea ON handoffs(owner_id, idea_id, created_at DESC);

-- Frozen material of a handoff. No foreign key to assets on purpose: the
-- handoff must stay auditable after the asset row is gone, and the delivery
-- check must still see that its material disappeared.
CREATE TABLE handoff_assets (
    handoff_id      TEXT NOT NULL REFERENCES handoffs(id) ON DELETE CASCADE,
    asset_id        TEXT NOT NULL,
    derivative_name TEXT NOT NULL,
    PRIMARY KEY (handoff_id, asset_id)
);
