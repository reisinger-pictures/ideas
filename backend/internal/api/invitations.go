package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf16"

	"github.com/reisinger-pictures/ideas/backend/internal/publication"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

// maxInvitationNote bounds the free note one guest can attach to a picture.
// It counts UTF-16 code units, the unit of the HTML maxlength attribute, so
// browser and server reject exactly the same input.
const maxInvitationNote = 2000

// noteUnits counts a note like the browser's maxlength: UTF-16 code units.
// Counting runes instead would let the server accept what the browser already
// stopped, or reject what it allowed, depending on the character.
func noteUnits(note string) int { return len(utf16.Encode([]rune(note))) }

// inviteForm carries a rejected save back into the invitation page: the notes
// and favourites of every picture are kept, and the error names what to fix.
type inviteForm struct {
	AssetID string
	Error   string
	// Notes and Favorites mirror the whole submitted form, not only the
	// rejected field: one bad note must not drop the edits of the others.
	Notes     map[string]string
	Favorites map[string]bool
}

type invitationRequest struct {
	Email string `json:"email"`
	Name  string `json:"name"`
}

// createInvitation makes a personal guest link for one publication. The
// token is answered once; only its hash is stored.
func (s *Server) createInvitation(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	var req invitationRequest
	if !s.decode(w, r, &req) {
		return
	}
	req.Email = strings.TrimSpace(req.Email)
	req.Name = strings.TrimSpace(req.Name)
	if len(req.Email) > 320 || len([]rune(req.Name)) > 200 {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "email or name is too long")
		return
	}
	if req.Email == "" && req.Name == "" {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "email or name is required")
		return
	}
	invited, err := s.pub.Invite(r.Context(), user.ID, r.PathValue("id"), req.Email, req.Name)
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, invited)
}

// publicationFeedback shows the owner every invitation of a stand with the
// guest's favourites and notes.
func (s *Server) publicationFeedback(w http.ResponseWriter, r *http.Request) {
	feedback, err := s.store.Invitations(r.Context(), session(r).User.ID, r.PathValue("id"))
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"invitations": feedback})
}

// invitationLabel is the German name of an invited guest on the page.
func invitationLabel(inv store.Invitation) string {
	name := strings.TrimSpace(inv.Name)
	email := strings.TrimSpace(inv.Email)
	switch {
	case name != "" && email != "" && name != email:
		return name + " (" + email + ")"
	case name != "":
		return name
	case email != "":
		return email
	default:
		return "dich"
	}
}

// invitationTarget resolves the token and enforces its optional password. It
// answers the request itself when the page cannot be shown.
func (s *Server) invitationTarget(w http.ResponseWriter, r *http.Request) (store.Invitation, store.Publication, bool) {
	invite := r.PathValue("invite")
	inv, p, err := s.pub.ResolveInvitation(r.Context(), invite)
	if err != nil {
		s.publicNotFound(w, r)
		return store.Invitation{}, store.Publication{}, false
	}
	if p.PasswordHash != "" && !s.unlockedCookie(r, inviteCookieName, p.ID) {
		s.render(w, s.unlockTmpl, http.StatusOK, unlockView{Action: "/i/" + invite + "/unlock"})
		return store.Invitation{}, store.Publication{}, false
	}
	return inv, p, true
}

// invitedPage renders the curated stand for one verified invitation, with the
// guest's own selection state. It never shows another recipient's decisions:
// both the identity and the selections are loaded by the invitation row.
func (s *Server) invitedPage(w http.ResponseWriter, r *http.Request) {
	inv, p, ok := s.invitationTarget(w, r)
	if !ok {
		return
	}
	s.renderInvitation(w, r, inv, p, inviteForm{})
}

// renderInvitation shows one invitation stand. form echoes a rejected save
// into its picture; a saved selection is confirmed after the redirect, so the
// guest hears a real status instead of landing silently at the top.
func (s *Server) renderInvitation(w http.ResponseWriter, r *http.Request, inv store.Invitation, p store.Publication, form inviteForm) {
	var snap publication.Snapshot
	if err := json.Unmarshal([]byte(p.Snapshot), &snap); err != nil {
		s.internal(w, r, err)
		return
	}
	escaped := url.PathEscape(r.PathValue("invite"))
	view := pageViewFor(snap,
		func(assetID string) string { return "/i/" + escaped + "/media/" + url.PathEscape(assetID) },
		"")
	view.Invite = r.PathValue("invite")
	view.Recipient = invitationLabel(inv)
	view.Error = form.Error

	selections, err := s.store.InvitationSelections(r.Context(), inv.ID)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	byAsset := make(map[string]store.GuestSelection, len(selections))
	for _, sel := range selections {
		byAsset[sel.AssetID] = sel
	}
	saved := r.URL.Query().Get("gespeichert")
	// Count what the page actually shows: a rejected save overrides the
	// stored selection with the submitted form.
	view.Favorites = 0
	for si := range view.Sections {
		for bi := range view.Sections[si].Blocks {
			block := &view.Sections[si].Blocks[bi]
			if block.Kind != "image" {
				continue
			}
			if sel, ok := byAsset[block.AssetID]; ok {
				block.Favorite = sel.Favorite
				block.Note = sel.Note
			}
			// The submitted form wins: a rejected save shows exactly what the
			// guest had typed and ticked on every picture.
			if favorite, ok := form.Favorites[block.AssetID]; ok {
				block.Favorite = favorite
			}
			if note, ok := form.Notes[block.AssetID]; ok {
				block.Note = note
			}
			if block.Favorite {
				view.Favorites++
			}
			if form.Error != "" && form.AssetID == block.AssetID {
				block.NoteInvalid = true
			}
		}
	}
	if saved != "" {
		view.Status = fmt.Sprintf("Auswahl gespeichert. Deine Favoriten: %d.", view.Favorites)
	}
	status := http.StatusOK
	if form.Error != "" {
		// The page is answered with the real error status, but as a page:
		// never a raw JSON body the guest cannot act on.
		status = http.StatusBadRequest
	}
	s.render(w, s.inviteTmpl, status, view)
}

// invitedUnlock is the password form of an invitation page. The cookie is
// scoped to /i/ and to this publication.
func (s *Server) invitedUnlock(w http.ResponseWriter, r *http.Request) {
	invite := r.PathValue("invite")
	_, p, err := s.pub.ResolveInvitation(r.Context(), invite)
	if err != nil {
		s.publicNotFound(w, r)
		return
	}
	s.unlockPublication(w, r, p, inviteCookieName, "/i/", "/i/"+invite+"/unlock", "/i/"+invite)
}

// invitedMedia serves a picture of the stand through the invitation, so the
// shared link token is never needed on this page.
func (s *Server) invitedMedia(w http.ResponseWriter, r *http.Request) {
	_, p, err := s.pub.ResolveInvitation(r.Context(), r.PathValue("invite"))
	if err != nil {
		s.publicNotFound(w, r)
		return
	}
	if p.PasswordHash != "" && !s.unlockedCookie(r, inviteCookieName, p.ID) {
		s.fail(w, r, http.StatusForbidden, "locked", "Dieses Moodboard ist geschützt.")
		return
	}
	s.servePublicationMedia(w, r, p, r.PathValue("assetID"))
}

// saveInvitationSelection stores a guest's favourites and notes for the whole
// page in one request, so unsaved choices on other pictures are never lost.
// Identity comes only from the verified invitation token in the path, and the
// asset must be part of that stand. A rejected save returns the page with the
// notes kept, never a JSON error body.
func (s *Server) saveInvitationSelection(w http.ResponseWriter, r *http.Request) {
	inv, p, ok := s.invitationTarget(w, r)
	if !ok {
		return
	}
	invite := r.PathValue("invite")
	ids, err := publicationAssetIDs(p)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	// Every picture posts one note of up to 2000 UTF-16 units. Worst case
	// that is 3 UTF-8 bytes per unit, tripled again by form percent-encoding,
	// plus the field name and the favourite flag: a fixed cap would reject a
	// large but valid stand.
	limit := int64(64<<10) + int64(len(ids))*int64(maxInvitationNote*9+512)
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := r.ParseForm(); err != nil {
		// ParseForm stops at the cut before it fills PostForm, so usually
		// nothing arrived; whatever it did read is still shown on retry.
		notes := make(map[string]string, len(ids))
		favorites := make(map[string]bool, len(ids))
		for _, assetID := range ids {
			if values, ok := r.PostForm["note-"+assetID]; ok && len(values) > 0 {
				notes[assetID] = strings.TrimSpace(values[0])
			}
			if values, ok := r.PostForm["favorite-"+assetID]; ok && len(values) > 0 {
				favorites[assetID] = values[0] == "1"
			}
		}
		s.renderInvitation(w, r, inv, p, inviteForm{
			Notes:     notes,
			Favorites: favorites,
			Error:     "Die Eingabe war zu groß oder ungültig. Bitte kürze die Notiz.",
		})
		return
	}
	selections, err := s.store.InvitationSelections(r.Context(), inv.ID)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	current := make(map[string]store.GuestSelection, len(selections))
	for _, sel := range selections {
		current[sel.AssetID] = sel
	}
	// Read every field before the first write: one bad field must not leave
	// the page half saved, and the rejected page must show all other edits.
	notes := make(map[string]string, len(ids))
	favorites := make(map[string]bool, len(ids))
	invalidID := ""
	invalidUnits := 0
	for _, assetID := range ids {
		note := strings.TrimSpace(r.PostFormValue("note-" + assetID))
		notes[assetID] = note
		favorites[assetID] = r.PostFormValue("favorite-"+assetID) == "1"
		if units := noteUnits(note); units > maxInvitationNote && invalidID == "" {
			invalidID, invalidUnits = assetID, units
		}
	}
	if invalidID != "" {
		s.renderInvitation(w, r, inv, p, inviteForm{
			AssetID:   invalidID,
			Notes:     notes,
			Favorites: favorites,
			Error: fmt.Sprintf(
				"Die Notiz ist zu lang: %d von höchstens %d Zeichen.",
				invalidUnits, maxInvitationNote,
			),
		})
		return
	}
	for _, assetID := range ids {
		favorite := favorites[assetID]
		note := notes[assetID]
		if sel, ok := current[assetID]; ok && sel.Favorite == favorite && sel.Note == note {
			continue
		}
		if err := s.store.UpsertInvitationSelection(r.Context(), inv.ID, p.ID, assetID, favorite, note); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				s.publicNotFound(w, r)
				return
			}
			s.internal(w, r, err)
			return
		}
	}
	http.Redirect(w, r, "/i/"+invite+"?gespeichert=alle#auswahl-status", http.StatusSeeOther)
}

// publicationAssetIDs lists the pictures of a stand in page order: image
// blocks and the runs that form galleries.
func publicationAssetIDs(p store.Publication) ([]string, error) {
	var snap publication.Snapshot
	if err := json.Unmarshal([]byte(p.Snapshot), &snap); err != nil {
		return nil, err
	}
	ids := make([]string, 0, 16)
	for _, section := range snap.Sections {
		for _, block := range section.Blocks {
			if block.Kind == "image" && block.AssetID != "" {
				ids = append(ids, block.AssetID)
			}
		}
	}
	return ids, nil
}
