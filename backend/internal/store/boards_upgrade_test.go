package store

import (
	"database/sql"
	"testing"
)

// boardEditorMigration rebuilds the blocks table to add the display switch and
// a gallery's ordered picture ids. The upgrade test builds a database as it
// looked before it.
const boardEditorMigration = "0013_board_block_editor.sql"

func seedBoardAsset(t *testing.T, db *sql.DB, id, owner, idea string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO assets
		(id, owner_id, idea_id, kind, original_name, stored_name, mime, bytes, sha256, created_at)
		VALUES (?, ?, ?, 'image', ?, ?, 'image/jpeg', 0, ?, ?)`,
		id, owner, idea, id+".jpg", id+".jpg", id, Now()); err != nil {
		t.Fatalf("seed asset %s: %v", id, err)
	}
}

func seedBoard(t *testing.T, db *sql.DB, id, owner string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO boards (id, owner_id, title, template, created_at, updated_at)
		VALUES (?, ?, 'Moodboard', 'hero', ?, ?)`, id, owner, Now(), Now()); err != nil {
		t.Fatalf("seed board %s: %v", id, err)
	}
}

func seedBoardSection(t *testing.T, db *sql.DB, id, board string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO sections (id, board_id, position, title, kind)
		VALUES (?, ?, 0, 'Kapitel', 'gallery')`, id, board); err != nil {
		t.Fatalf("seed section %s: %v", id, err)
	}
}

func seedBlock(t *testing.T, db *sql.DB, id, section, kind, assetID, ideaID, text string, pinned int) {
	t.Helper()
	var asset, idea any
	if assetID != "" {
		asset = assetID
	}
	if ideaID != "" {
		idea = ideaID
	}
	if _, err := db.Exec(`INSERT INTO blocks (id, section_id, position, kind, asset_id, idea_id, text, pinned)
		VALUES (?, ?, 0, ?, ?, ?, ?, ?)`, id, section, kind, asset, idea, text, pinned); err != nil {
		t.Fatalf("seed block %s: %v", id, err)
	}
}

// TestBlockEditorMigrationRebuildsBlocks proves an existing board survives the
// blocks rebuild of 0013 with its references, and that the rebuilt table keeps
// the foreign keys: a deleted asset clears asset_id, a deleted section takes
// its blocks with it.
func TestBlockEditorMigrationRebuildsBlocks(t *testing.T) {
	dir := legacyStore(t, boardEditorMigration, func(db *sql.DB) {
		seedUser(t, db, "user_a")
		seedIdea(t, db, "idea_a", "user_a")
		seedBoardAsset(t, db, "asset_a", "user_a", "idea_a")
		seedBoard(t, db, "board_a", "user_a")
		seedBoardSection(t, db, "sec_a", "board_a")
		seedBlock(t, db, "blk_image", "sec_a", "image", "asset_a", "idea_a", "Bild", 1)
		seedBlock(t, db, "blk_text", "sec_a", "text", "", "", "Notiz", 0)
	})

	st, err := Open(dir)
	if err != nil {
		t.Fatalf("upgrade store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	// Both rows survive with their old values; the new columns default.
	var kind, assetID, ideaID, text, display, assetIDs string
	var pinned int
	if err := st.DB.QueryRow(`SELECT kind, COALESCE(asset_id, ''), COALESCE(idea_id, ''),
		text, pinned, display, asset_ids FROM blocks WHERE id = 'blk_image'`).
		Scan(&kind, &assetID, &ideaID, &text, &pinned, &display, &assetIDs); err != nil {
		t.Fatalf("read migrated block: %v", err)
	}
	if kind != "image" || assetID != "asset_a" || ideaID != "idea_a" || text != "Bild" || pinned != 1 {
		t.Fatalf("block changed by the rebuild: %s/%s/%s/%q/%d", kind, assetID, ideaID, text, pinned)
	}
	if display != "" || assetIDs != "" {
		t.Fatalf("new columns = %q/%q, want empty defaults", display, assetIDs)
	}
	var total int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM blocks`).Scan(&total); err != nil {
		t.Fatalf("count blocks: %v", err)
	}
	if total != 2 {
		t.Fatalf("blocks after the migration = %d, want 2 (none dropped)", total)
	}

	type fk struct{ table, onDelete string }
	fks := map[string]fk{}
	rows, err := st.DB.Query(`SELECT "table", "from", on_delete FROM pragma_foreign_key_list('blocks')`)
	if err != nil {
		t.Fatalf("foreign key list: %v", err)
	}
	for rows.Next() {
		var table, from, onDelete string
		if err := rows.Scan(&table, &from, &onDelete); err != nil {
			t.Fatalf("scan foreign key: %v", err)
		}
		fks[from] = fk{table: table, onDelete: onDelete}
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("foreign key list: %v", err)
	}
	rows.Close()
	for from, want := range map[string]fk{
		"section_id": {"sections", "CASCADE"},
		"asset_id":   {"assets", "SET NULL"},
		"idea_id":    {"ideas", "SET NULL"},
	} {
		if got := fks[from]; got != want {
			t.Fatalf("%s foreign key = %+v, want %+v", from, got, want)
		}
	}

	// ON DELETE SET NULL for asset_id still holds on the rebuilt table.
	if _, err := st.DB.Exec(`DELETE FROM assets WHERE id = 'asset_a'`); err != nil {
		t.Fatalf("delete asset: %v", err)
	}
	var cleared sql.NullString
	if err := st.DB.QueryRow(`SELECT asset_id FROM blocks WHERE id = 'blk_image'`).Scan(&cleared); err != nil {
		t.Fatalf("read cleared asset: %v", err)
	}
	if cleared.Valid {
		t.Fatalf("asset_id = %q after the asset delete, want NULL", cleared.String)
	}

	// The section cascade still removes its blocks.
	if _, err := st.DB.Exec(`DELETE FROM sections WHERE id = 'sec_a'`); err != nil {
		t.Fatalf("delete section: %v", err)
	}
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM blocks`).Scan(&total); err != nil {
		t.Fatalf("count blocks after section delete: %v", err)
	}
	if total != 0 {
		t.Fatalf("blocks survived their section: %d", total)
	}

	// No row violates the rebuilt schema and no rebuild table was left behind.
	check, err := st.DB.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatalf("foreign key check: %v", err)
	}
	defer check.Close()
	if check.Next() {
		t.Fatal("foreign_key_check reported a violation")
	}
	if err := check.Err(); err != nil {
		t.Fatalf("foreign key check: %v", err)
	}
	var leftover int
	if err := st.DB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'blocks_new'`).Scan(&leftover); err != nil {
		t.Fatalf("look for blocks_new: %v", err)
	}
	if leftover != 0 {
		t.Fatal("rebuild table blocks_new survived the migration")
	}
}
