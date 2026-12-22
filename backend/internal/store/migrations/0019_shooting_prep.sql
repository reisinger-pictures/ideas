-- Shooting preparation: props, shopping list, outfits, colours, locations,
-- light sketches and camera data bound to one idea. A shopping row carries
-- its price here, but costs are only ever read through owner-scoped queries;
-- shared stands select the columns without price_cents.
CREATE TABLE prep_items (
    id          TEXT PRIMARY KEY,
    idea_id     TEXT NOT NULL REFERENCES ideas(id) ON DELETE CASCADE,
    kind        TEXT NOT NULL
                CHECK (kind IN ('prop', 'shopping', 'outfit', 'color', 'location', 'light', 'camera')),
    title       TEXT NOT NULL,
    note        TEXT NOT NULL DEFAULT '',
    quantity    INTEGER NOT NULL DEFAULT 1,
    price_cents INTEGER NOT NULL DEFAULT 0,
    position    INTEGER NOT NULL DEFAULT 0,
    created_at  TEXT NOT NULL,
    updated_at  TEXT NOT NULL
);
CREATE INDEX prep_items_idea ON prep_items(idea_id, kind, position);
