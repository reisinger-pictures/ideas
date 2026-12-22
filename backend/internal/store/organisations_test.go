package store

import (
	"context"
	"errors"
	"testing"
)

func TestOrganisationBrandingIsSharedPerOrganisation(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	alice := testUser(t, st, "alice@example.test")
	bob := testUser(t, st, "bob@example.test")
	carol := testUser(t, st, "carol@example.test")

	org, err := st.CreateOrganisation(ctx, "Studio Nord")
	if err != nil {
		t.Fatalf("create organisation: %v", err)
	}
	for _, u := range []UserRecord{alice, bob} {
		if err := st.AssignOrganisation(ctx, u.ID, org.ID); err != nil {
			t.Fatalf("assign %s: %v", u.Email, err)
		}
	}

	// A fresh organisation has no branding but a stable identity.
	got, err := st.OrganisationForUser(ctx, alice.ID)
	if err != nil {
		t.Fatalf("organisation of alice: %v", err)
	}
	if got.ID != org.ID || got.Name != "Studio Nord" || !got.Branding.IsZero() {
		t.Fatalf("fresh organisation = %+v", got)
	}

	want := Branding{Name: "Studio Nord", Tagline: "Fotografie mit Weitblick", Accent: "#AABBCC"}
	if _, err := st.SaveOrganisationBranding(ctx, alice.ID, want); err != nil {
		t.Fatalf("save branding: %v", err)
	}
	for _, u := range []UserRecord{alice, bob} {
		got, err := st.BrandingForUser(ctx, u.ID)
		if err != nil {
			t.Fatalf("branding of %s: %v", u.Email, err)
		}
		if got != want {
			t.Fatalf("branding of %s = %+v, want %+v", u.Email, got, want)
		}
	}

	// Without an organisation there is nothing to save and nothing to show.
	if _, err := st.OrganisationForUser(ctx, carol.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("organisation of carol = %v, want ErrNotFound", err)
	}
	if got, err := st.BrandingForUser(ctx, carol.ID); err != nil || !got.IsZero() {
		t.Fatalf("branding of carol = %+v, %v; want empty", got, err)
	}
	if _, err := st.SaveOrganisationBranding(ctx, carol.ID, want); !errors.Is(err, ErrNotFound) {
		t.Fatalf("save without organisation = %v, want ErrNotFound", err)
	}
}

func TestOrganisationsKeepTheirBrandingApart(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	alice := testUser(t, st, "alice@example.test")
	bob := testUser(t, st, "bob@example.test")
	north, err := st.CreateOrganisation(ctx, "Studio Nord")
	if err != nil {
		t.Fatalf("create north: %v", err)
	}
	south, err := st.CreateOrganisation(ctx, "Studio Süd")
	if err != nil {
		t.Fatalf("create south: %v", err)
	}
	if err := st.AssignOrganisation(ctx, alice.ID, north.ID); err != nil {
		t.Fatalf("assign alice: %v", err)
	}
	if err := st.AssignOrganisation(ctx, bob.ID, south.ID); err != nil {
		t.Fatalf("assign bob: %v", err)
	}
	if _, err := st.SaveOrganisationBranding(ctx, alice.ID, Branding{Name: "Nord"}); err != nil {
		t.Fatalf("save north: %v", err)
	}
	if _, err := st.SaveOrganisationBranding(ctx, bob.ID, Branding{Name: "Süd"}); err != nil {
		t.Fatalf("save south: %v", err)
	}
	if got, _ := st.BrandingForUser(ctx, alice.ID); got.Name != "Nord" {
		t.Fatalf("alice branding = %+v", got)
	}
	if got, _ := st.BrandingForUser(ctx, bob.ID); got.Name != "Süd" {
		t.Fatalf("bob branding = %+v", got)
	}
}

func TestDeletingOrganisationDetachesMembers(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	alice := testUser(t, st, "alice@example.test")
	org, err := st.CreateOrganisation(ctx, "Kurzlebig")
	if err != nil {
		t.Fatalf("create organisation: %v", err)
	}
	if err := st.AssignOrganisation(ctx, alice.ID, org.ID); err != nil {
		t.Fatalf("assign: %v", err)
	}
	if _, err := st.DB.ExecContext(ctx, `DELETE FROM organisations WHERE id = ?`, org.ID); err != nil {
		t.Fatalf("delete organisation: %v", err)
	}
	if _, err := st.OrganisationForUser(ctx, alice.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("organisation after delete = %v, want ErrNotFound", err)
	}
	// The account itself survives the organisation.
	if _, err := st.UserByID(ctx, alice.ID); err != nil {
		t.Fatalf("user after organisation delete: %v", err)
	}
}

func TestAssignOrganisationNeedsAUser(t *testing.T) {
	ctx := context.Background()
	st := openTest(t)
	org, err := st.CreateOrganisation(ctx, "Leer")
	if err != nil {
		t.Fatalf("create organisation: %v", err)
	}
	if err := st.AssignOrganisation(ctx, "user_missing", org.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("assign to missing user = %v, want ErrNotFound", err)
	}
}
