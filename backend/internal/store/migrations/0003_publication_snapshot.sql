-- A publication is an immutable snapshot: deleting an asset from the library
-- must not remove its already-published derivative. The asset id stays as a
-- historical reference (no foreign key), the derivative file is owned by the
-- publication.
CREATE TABLE publication_assets_v2 (
    publication_id  TEXT NOT NULL REFERENCES publications(id) ON DELETE CASCADE,
    asset_id        TEXT NOT NULL,
    derivative_name TEXT NOT NULL,
    PRIMARY KEY (publication_id, asset_id)
);

INSERT INTO publication_assets_v2 (publication_id, asset_id, derivative_name)
SELECT publication_id, asset_id, derivative_name FROM publication_assets;

DROP TABLE publication_assets;

ALTER TABLE publication_assets_v2 RENAME TO publication_assets;
