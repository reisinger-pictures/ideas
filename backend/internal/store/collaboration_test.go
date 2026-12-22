package store

import (
	"context"
	"testing"
)

// TestAddIdeaCommentReindexesSearch: idea_search includes comment bodies, so a
// fresh comment must be findable without waiting for a later idea write.
func TestAddIdeaCommentReindexesSearch(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	owner := testUser(t, st, "owner@example.test")
	idea, err := st.CreateIdea(ctx, owner.ID, "Kommentar", "", "")
	if err != nil {
		t.Fatalf("create idea: %v", err)
	}
	found := func(query string) []Idea {
		t.Helper()
		ideas, err := st.ListIdeas(ctx, ListFilter{OwnerID: owner.ID, Query: query})
		if err != nil {
			t.Fatalf("search %q: %v", query, err)
		}
		return ideas
	}
	if got := found("Quallenboot"); len(got) != 0 {
		t.Fatalf("comment text found before the comment: %+v", got)
	}
	if _, err := st.AddIdeaComment(ctx, owner.ID, idea.ID, "Ein Quallenboot am Strand"); err != nil {
		t.Fatalf("add comment: %v", err)
	}
	if got := found("Quallenboot"); len(got) != 1 || got[0].ID != idea.ID {
		t.Fatalf("fresh comment not searchable: %+v", got)
	}
}

// TestEditGrantCannotChangeLifecycleFlags: the store enforces the same rule as
// the API. An editor may change content and status, never favorite or archived.
func TestEditGrantCannotChangeLifecycleFlags(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	owner := testUser(t, st, "owner@example.test")
	editor := testUser(t, st, "editor@example.test")
	idea, err := st.CreateIdea(ctx, owner.ID, "Geteilt", "", "")
	if err != nil {
		t.Fatalf("create idea: %v", err)
	}
	if err := st.Grant(ctx, owner.ID, idea.ID, editor.ID, CapabilityEdit); err != nil {
		t.Fatalf("grant edit: %v", err)
	}
	updated, err := st.UpdateIdea(ctx, editor.ID, idea.ID, "Neuer Titel", "Neuer Text", "developed", true, true)
	if err != nil {
		t.Fatalf("editor update: %v", err)
	}
	if updated.Favorite || updated.Archived {
		t.Fatalf("editor changed lifecycle flags: %+v", updated)
	}
	if updated.Title != "Neuer Titel" || updated.Status != "developed" {
		t.Fatalf("editor content not stored: %+v", updated)
	}
	// The owner is not restricted.
	if _, err := st.UpdateIdea(ctx, owner.ID, idea.ID, "Titel", "", "inbox", true, true); err != nil {
		t.Fatalf("owner update: %v", err)
	}
	got, _, err := st.GetIdeaReadable(ctx, owner.ID, idea.ID)
	if err != nil || !got.Favorite || !got.Archived {
		t.Fatalf("owner lifecycle = %+v err=%v", got, err)
	}
}
