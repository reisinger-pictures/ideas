package api_test

import (
	"archive/zip"
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"os"
	"testing"

	"github.com/reisinger-pictures/ideas/backend/internal/config"
	"github.com/reisinger-pictures/ideas/backend/internal/media"
)

type zipEntry struct {
	name string
	data []byte
}

func zipBytes(t *testing.T, entries ...zipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, entry := range entries {
		w, err := zw.Create(entry.name)
		if err != nil {
			t.Fatalf("zip create: %v", err)
		}
		if _, err := w.Write(entry.data); err != nil {
			t.Fatalf("zip write: %v", err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func (a *testApp) uploadCollection(u *testUser, ideaID, fileName string, data []byte, name string) *http.Response {
	a.t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", fileName)
	if err != nil {
		a.t.Fatalf("multipart: %v", err)
	}
	if _, err := part.Write(data); err != nil {
		a.t.Fatalf("multipart write: %v", err)
	}
	if name != "" {
		if err := mw.WriteField("name", name); err != nil {
			a.t.Fatalf("multipart field: %v", err)
		}
	}
	if err := mw.Close(); err != nil {
		a.t.Fatalf("multipart close: %v", err)
	}
	return a.do(u.client, http.MethodPost, "/api/ideas/"+ideaID+"/collections", &buf, u, mw.FormDataContentType())
}

// TestCollectionImportListAndDelete covers the explicit offline collection:
// one archive import creates it, it is listed owner-only, and deleting it
// removes the member assets with their files.
func TestCollectionImportListAndDelete(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	bob := a.login("bob@example.test")
	ideaID := a.createIdea(alice, "Sammlung")["id"].(string)

	archive := zipBytes(t,
		zipEntry{"strand.jpg", testJPEG(t)},
		zipEntry{"gesperrt-Rot.jpg", testJPEGVariant(t, 30)},
		zipEntry{"kaputt.jpg", append([]byte{0xff, 0xd8, 0xff, 0xe0}, bytes.Repeat([]byte{0x41}, 32)...)},
	)
	resp := a.uploadCollection(alice, ideaID, "urlaub.zip", archive, "")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("collection import = %d: %s", resp.StatusCode, body(t, resp))
	}
	created := decode(t, resp)
	collection := created["collection"].(map[string]any)
	collectionID := collection["id"].(string)
	if collection["name"] != "urlaub" || collection["asset_count"].(float64) != 2 {
		t.Fatalf("collection = %+v", collection)
	}
	if assets := created["assets"].([]any); len(assets) != 2 {
		t.Fatalf("imported assets = %+v", assets)
	}
	if rejected := created["rejected"].([]any); len(rejected) != 1 ||
		rejected[0].(map[string]any)["error"] != "unsupported" {
		t.Fatalf("rejected = %+v", created["rejected"])
	}

	list := decode(t, a.jsonRequest(alice, http.MethodGet, "/api/ideas/"+ideaID+"/collections", nil))
	if collections := list["collections"].([]any); len(collections) != 1 {
		t.Fatalf("collections = %+v", list["collections"])
	}
	// Another account sees and deletes nothing, even with the exact id.
	if resp := a.jsonRequest(bob, http.MethodGet, "/api/ideas/"+ideaID+"/collections", nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign collection list = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if resp := a.jsonRequest(bob, http.MethodDelete, "/api/collections/"+collectionID, nil); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("foreign collection delete = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	storedNames := func() []string {
		rows, err := a.store.DB.Query(`SELECT stored_name FROM assets WHERE idea_id = ?`, ideaID)
		if err != nil {
			t.Fatalf("stored names: %v", err)
		}
		defer rows.Close()
		var names []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				t.Fatalf("scan: %v", err)
			}
			names = append(names, name)
		}
		return names
	}
	names := storedNames()
	if len(names) != 2 {
		t.Fatalf("stored assets = %d, want 2", len(names))
	}
	for _, name := range names {
		if _, err := os.Stat(media.OriginalPath(a.dataDir, name)); err != nil {
			t.Fatalf("original %s missing before delete: %v", name, err)
		}
	}

	resp = a.jsonRequest(alice, http.MethodDelete, "/api/collections/"+collectionID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete collection = %d", resp.StatusCode)
	}
	deleted := decode(t, resp)
	if deleted["deleted_assets"].(float64) != 2 || deleted["kept_assets"].(float64) != 0 {
		t.Fatalf("delete summary = %+v", deleted)
	}
	for _, name := range names {
		if _, err := os.Stat(media.OriginalPath(a.dataDir, name)); !os.IsNotExist(err) {
			t.Fatalf("original %s survived the collection delete: %v", name, err)
		}
	}
	detail := decode(t, a.jsonRequest(alice, http.MethodGet, "/api/ideas/"+ideaID, nil))
	if assets := detail["assets"].([]any); len(assets) != 0 {
		t.Fatalf("assets after delete = %+v", assets)
	}
	list = decode(t, a.jsonRequest(alice, http.MethodGet, "/api/ideas/"+ideaID+"/collections", nil))
	if collections := list["collections"].([]any); len(collections) != 0 {
		t.Fatalf("collection survived the delete: %+v", collections)
	}
}

// TestCollectionDeleteKeepsPublishedAssets is the safe-cleanup case: a file a
// publication still needs stays, the collection itself is gone.
func TestCollectionDeleteKeepsPublishedAssets(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Veröffentlicht")["id"].(string)
	archive := zipBytes(t, zipEntry{"strand.jpg", testJPEG(t)})
	resp := a.uploadCollection(alice, ideaID, "freigabe.zip", archive, "Freigabe")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("collection import = %d", resp.StatusCode)
	}
	created := decode(t, resp)
	collectionID := created["collection"].(map[string]any)["id"].(string)
	assetID := created["assets"].([]any)[0].(map[string]any)["id"].(string)

	// Publish a board that shows the asset.
	resp = a.jsonRequest(alice, http.MethodPost, "/api/boards", map[string]string{"title": "Board", "idea_id": ideaID})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create board = %d", resp.StatusCode)
	}
	boardID := decode(t, resp)["board"].(map[string]any)["id"].(string)
	content := map[string]any{"sections": []map[string]any{{
		"title": "Kapitel", "kind": "gallery",
		"blocks": []map[string]any{{"kind": "image", "asset_id": assetID, "text": "Bild"}},
	}}}
	if resp := a.jsonRequest(alice, http.MethodPut, "/api/boards/"+boardID, content); resp.StatusCode != http.StatusOK {
		t.Fatalf("put board = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if resp := a.jsonRequest(alice, http.MethodPost, "/api/boards/"+boardID+"/publications", map[string]any{"password": ""}); resp.StatusCode != http.StatusCreated {
		t.Fatalf("publish = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}

	resp = a.jsonRequest(alice, http.MethodDelete, "/api/collections/"+collectionID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete collection = %d", resp.StatusCode)
	}
	summary := decode(t, resp)
	if summary["deleted_assets"].(float64) != 0 || summary["kept_assets"].(float64) != 1 {
		t.Fatalf("delete summary = %+v", summary)
	}
	// The asset, its preview and its file survive.
	if resp := a.do(alice.client, http.MethodGet, "/api/assets/"+assetID+"/preview", nil, nil, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("kept asset preview = %d", resp.StatusCode)
	} else {
		resp.Body.Close()
	}
	if resp := a.jsonRequest(alice, http.MethodGet, "/api/ideas/"+ideaID+"/collections", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("collection list = %d", resp.StatusCode)
	} else if collections := decode(t, resp)["collections"].([]any); len(collections) != 0 {
		t.Fatalf("collection survived: %+v", collections)
	}
}

// TestCollectionDeleteKeepsSharedAndPreexistingAssets is the data-loss guard:
// deleting one collection only drops assets its own import created. An asset
// shared with a second collection and an upload that existed before the import
// stay, with their files.
func TestCollectionDeleteKeepsSharedAndPreexistingAssets(t *testing.T) {
	a := newTestApp(t)
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Geteilt")["id"].(string)

	up := a.upload(alice, ideaID, "vorher.jpg", testJPEG(t))
	if up.StatusCode != http.StatusCreated {
		t.Fatalf("pre-existing upload = %d", up.StatusCode)
	}
	preExistingID := decode(t, up)["asset"].(map[string]any)["id"].(string)

	// The archive repeats the pre-existing upload and adds one new image.
	archive := zipBytes(t,
		zipEntry{"vorher.jpg", testJPEG(t)},
		zipEntry{"import.jpg", testJPEGVariant(t, 30)},
	)
	resp := a.uploadCollection(alice, ideaID, "import.zip", archive, "Import")
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("collection import = %d: %s", resp.StatusCode, body(t, resp))
	}
	created := decode(t, resp)
	collectionID := created["collection"].(map[string]any)["id"].(string)
	var importedID string
	for _, entry := range created["assets"].([]any) {
		if id := entry.(map[string]any)["id"].(string); id != preExistingID {
			importedID = id
		}
	}
	if importedID == "" {
		t.Fatalf("imported assets = %+v", created["assets"])
	}

	// A second collection shares the imported asset; the pre-existing upload
	// is only a member of the first one and carries no import provenance.
	second, err := a.store.CreateCollection(context.Background(), alice.id, ideaID, "Zweite")
	if err != nil {
		t.Fatalf("second collection: %v", err)
	}
	if err := a.store.AddCollectionAsset(context.Background(), alice.id, second.ID, importedID); err != nil {
		t.Fatalf("share imported asset: %v", err)
	}

	resp = a.jsonRequest(alice, http.MethodDelete, "/api/collections/"+collectionID, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("delete collection = %d", resp.StatusCode)
	}
	summary := decode(t, resp)
	if summary["deleted_assets"].(float64) != 0 || summary["kept_assets"].(float64) != 2 {
		t.Fatalf("delete summary = %+v", summary)
	}
	for _, id := range []string{importedID, preExistingID} {
		if resp := a.do(alice.client, http.MethodGet, "/api/assets/"+id+"/preview", nil, nil, ""); resp.StatusCode != http.StatusOK {
			t.Fatalf("asset %s did not survive: %d", id, resp.StatusCode)
		} else {
			resp.Body.Close()
		}
	}
	var stored string
	if err := a.store.DB.QueryRow(`SELECT stored_name FROM assets WHERE id = ?`, preExistingID).Scan(&stored); err != nil {
		t.Fatalf("stored name: %v", err)
	}
	if _, err := os.Stat(media.OriginalPath(a.dataDir, stored)); err != nil {
		t.Fatalf("pre-existing original was removed: %v", err)
	}
	// The second collection still owns its shared member.
	if members, err := a.store.CollectionAssets(context.Background(), alice.id, second.ID); err != nil || len(members) != 1 || members[0].ID != importedID {
		t.Fatalf("second collection members = %+v err=%v", members, err)
	}
}

// TestCollectionRejectsInvalidArchive: a non-ZIP and an archive without a
// single importable entry leave no collection and no stored files behind.
func TestCollectionRejectsInvalidArchive(t *testing.T) {
	a := newTestAppWith(t, func(c *config.Config) { c.MaxPixels = 10 })
	alice := a.login("alice@example.test")
	ideaID := a.createIdea(alice, "Kaputt")["id"].(string)

	resp := a.uploadCollection(alice, ideaID, "kein.zip", []byte("kein archiv"), "")
	if resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("non-zip = %d", resp.StatusCode)
	}
	resp = a.uploadCollection(alice, ideaID, "gross.zip", zipBytes(t, zipEntry{"gross.jpg", testJPEG(t)}), "")
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("archive without importable files = %d", resp.StatusCode)
	}
	if errCode := decode(t, resp)["error"]; errCode != "no_importable_files" {
		t.Fatalf("error = %v", errCode)
	}
	list := decode(t, a.jsonRequest(alice, http.MethodGet, "/api/ideas/"+ideaID+"/collections", nil))
	if collections := list["collections"].([]any); len(collections) != 0 {
		t.Fatalf("rejected import left a collection: %+v", collections)
	}
	var assets int
	if err := a.store.DB.QueryRow(`SELECT COUNT(*) FROM assets WHERE idea_id = ?`, ideaID).Scan(&assets); err != nil {
		t.Fatalf("count assets: %v", err)
	}
	if assets != 0 {
		t.Fatalf("rejected import left %d asset(s)", assets)
	}
}
