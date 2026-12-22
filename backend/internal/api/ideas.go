package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/reisinger-pictures/ideas/backend/internal/linkimport"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

var ideaStatuses = map[string]bool{
	"inbox": true, "developed": true, "planned": true, "done": true, "paused": true, "dropped": true,
}

func validStatus(s string) bool { return ideaStatuses[s] }

func boolParam(v string) bool {
	switch strings.ToLower(v) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func (s *Server) listIdeas(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	if offset < 0 {
		offset = 0
	}
	f := store.ListFilter{
		OwnerID:  user.ID,
		Query:    strings.TrimSpace(q.Get("q")),
		Status:   q.Get("status"),
		Tag:      q.Get("tag"),
		Favorite: boolParam(q.Get("favorite")),
		Archived: boolParam(q.Get("archived")),
		Limit:    limit,
		Offset:   offset,
	}
	if f.Status != "" && !validStatus(f.Status) {
		s.fail(w, r, http.StatusBadRequest, "invalid_status", "unknown status")
		return
	}
	ideas, err := s.store.ListIdeas(r.Context(), f)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	images, err := s.store.IdeaImages(r.Context(), user.ID)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	for i := range ideas {
		if ids := images[ideas[i].ID]; len(ids) > 0 {
			ideas[i].CoverAssetID = ids[0]
			ideas[i].ImageAssetIDs = ids
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ideas": ideas})
}

// listSharedIdeas serves the "Mit mir geteilt" inbox: ideas the signed-in
// account may read through an active grant, without owner-only fields.
func (s *Server) listSharedIdeas(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	ideas, err := s.store.ListSharedIdeas(r.Context(), user.ID)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ideas": ideas})
}

type createIdeaRequest struct {
	Title     string `json:"title"`
	Body      string `json:"body"`
	ClientID  string `json:"client_id"`
	SourceURL string `json:"source_url"`
}

func (s *Server) createIdea(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	var req createIdeaRequest
	if !s.decode(w, r, &req) {
		return
	}
	req.Title = strings.TrimSpace(req.Title)
	if len([]rune(req.Title)) > 300 || len([]rune(req.Body)) > 200_000 || len(req.ClientID) > 128 {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "title, body or client id is too long")
		return
	}
	sourceURL := strings.TrimSpace(req.SourceURL)
	if sourceURL != "" {
		var ok bool
		if sourceURL, ok = validSourceURL(sourceURL); !ok {
			s.fail(w, r, http.StatusBadRequest, "invalid_source_url", "source_url must be an http(s) link without credentials")
			return
		}
	}
	idea, err := s.store.CreateIdea(r.Context(), user.ID, req.Title, req.Body, req.ClientID)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	if sourceURL != "" {
		sourceID, err := s.store.EnsureSource(r.Context(), idea.ID, sourceURL)
		if err != nil {
			s.internal(w, r, err)
			return
		}
		if err := s.store.SetSourceStatus(r.Context(), sourceID, "pending", ""); err != nil {
			s.internal(w, r, err)
			return
		}
		if _, err := s.store.EnqueueJob(r.Context(), user.ID, "link-import",
			"link-import:"+sourceID, linkimport.JobPayload{IdeaID: idea.ID, URL: sourceURL}); err != nil {
			s.failStore(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusCreated, map[string]any{"idea": idea})
}

type ideaDetail struct {
	Idea           store.Idea                   `json:"idea"`
	Role           string                       `json:"role"`
	Assets         any                          `json:"assets"`
	Sources        []map[string]string          `json:"sources,omitempty"`
	LinkCandidates []store.LinkCandidate        `json:"link_candidates,omitempty"`
	Comments       map[string]map[string]string `json:"comments,omitempty"`
	// IdeaComments is the collaboration discussion, visible to every account
	// with read access. Comments holds the owner-only notes on assets.
	IdeaComments []store.IdeaComment `json:"idea_comments,omitempty"`
	AIResults    []map[string]any    `json:"ai_results,omitempty"`
	Grants       []map[string]string `json:"grants,omitempty"`
	PersonLinks  []store.PersonLink  `json:"person_links,omitempty"`
	// Prep is the shooting preparation. A reader's items carry no price.
	Prep []store.PrepItem `json:"prep,omitempty"`
	// The portal context is owner-only. A reader never receives these
	// fields, and the shooting links grant nobody access.
	Shootings        []store.Shooting `json:"shootings,omitempty"`
	FinishedAssetIDs []string         `json:"finished_asset_ids,omitempty"`
	Handoffs         []store.Handoff  `json:"handoffs,omitempty"`
}

// setCover names the first shareable image of the idea, so the detail page
// can open with a photo the same way the inbox card does. Red-marked images
// never become a cover.
func setCover(idea *store.Idea, ids []string) {
	if len(ids) == 0 {
		return
	}
	idea.CoverAssetID = ids[0]
	idea.ImageAssetIDs = ids
}

// imageIDs keeps the image assets an owner may see, in upload order.
func imageIDs(assets []store.Asset) []string {
	var ids []string
	for _, a := range assets {
		if a.Kind == "image" && !a.Red {
			ids = append(ids, a.ID)
		}
	}
	return ids
}

// sharedImageIDs does the same for a reader: SharedAssets already excludes red
// and unapproved yellow images.
func sharedImageIDs(assets []store.SharedAsset) []string {
	var ids []string
	for _, a := range assets {
		if a.Kind == "image" {
			ids = append(ids, a.ID)
		}
	}
	return ids
}

func (s *Server) getIdea(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	id := r.PathValue("id")
	idea, owner, err := s.store.GetIdeaReadable(r.Context(), user.ID, id)
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	detail := ideaDetail{Idea: idea, Role: "reader", Assets: []store.Asset{}}
	if !owner {
		capability, _, err := s.store.IdeaAccess(r.Context(), user.ID, id)
		if err != nil {
			s.failStore(w, r, err)
			return
		}
		detail.Role = string(capability)
		if capability == store.CapabilityRead {
			// Keep the established reader role name for read-only grants.
			detail.Role = "reader"
		}
	}
	if detail.IdeaComments, err = s.store.IdeaComments(r.Context(), user.ID, id); err != nil {
		s.internal(w, r, err)
		return
	}
	if !owner {
		assets, err := s.store.SharedAssets(r.Context(), id)
		if err != nil {
			s.internal(w, r, err)
			return
		}
		detail.Assets = assets
		setCover(&detail.Idea, sharedImageIDs(assets))
		// A shared stand lists the preparation but never its costs: PrepItems
		// does not even select the price column.
		if detail.Prep, err = s.store.PrepItems(r.Context(), id); err != nil {
			s.internal(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, detail)
		return
	}
	detail.Role = "owner"
	assets, err := s.store.Assets(r.Context(), user.ID, id)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	detail.Assets = assets
	setCover(&detail.Idea, imageIDs(assets))
	if detail.Prep, err = s.store.OwnerPrepItems(r.Context(), user.ID, id); err != nil {
		s.internal(w, r, err)
		return
	}
	if detail.Sources, err = s.store.Sources(r.Context(), id); err != nil {
		s.internal(w, r, err)
		return
	}
	if detail.LinkCandidates, err = s.store.LinkCandidates(r.Context(), user.ID, id); err != nil {
		s.internal(w, r, err)
		return
	}
	comments := map[string]map[string]string{}
	for _, a := range assets {
		c, err := s.store.AssetComment(r.Context(), id, a.ID)
		if err == nil {
			comments[a.ID] = c
			continue
		}
		if !errors.Is(err, store.ErrNotFound) {
			s.internal(w, r, err)
			return
		}
	}
	detail.Comments = comments
	if detail.AIResults, err = s.store.AIResults(r.Context(), user.ID, id); err != nil {
		s.internal(w, r, err)
		return
	}
	if detail.Grants, err = s.store.Grants(r.Context(), user.ID, id); err != nil {
		s.internal(w, r, err)
		return
	}
	if detail.PersonLinks, err = s.store.PersonLinks(r.Context(), user.ID, id); err != nil {
		s.internal(w, r, err)
		return
	}
	if detail.Shootings, err = s.store.IdeaShootings(r.Context(), user.ID, id); err != nil {
		s.internal(w, r, err)
		return
	}
	if detail.FinishedAssetIDs, err = s.store.FinishedAssetIDs(r.Context(), user.ID, id); err != nil {
		s.internal(w, r, err)
		return
	}
	if detail.Handoffs, err = s.store.IdeaHandoffs(r.Context(), user.ID, id); err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, detail)
}

type updateIdeaRequest struct {
	Title    *string `json:"title"`
	Body     *string `json:"body"`
	Status   *string `json:"status"`
	Favorite *bool   `json:"favorite"`
	Archived *bool   `json:"archived"`
}

func (s *Server) patchIdea(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	id := r.PathValue("id")
	// Shared editing is an explicit edit grant; the owner always has it.
	if _, _, err := s.store.RequireIdeaCapability(r.Context(), user.ID, id, store.CapabilityEdit); err != nil {
		s.failStore(w, r, err)
		return
	}
	current, owner, err := s.store.GetIdeaReadable(r.Context(), user.ID, id)
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	var req updateIdeaRequest
	if !s.decode(w, r, &req) {
		return
	}
	// favorite and archived are the owner's lifecycle flags. An edit grant
	// covers the content and the status, not the owner's filing. The editor
	// UI echoes the current flags on every save; unchanged values stay fine.
	if !owner &&
		((req.Favorite != nil && *req.Favorite != current.Favorite) ||
			(req.Archived != nil && *req.Archived != current.Archived)) {
		s.fail(w, r, http.StatusForbidden, "owner_only", "only the owner may change favorite or archived")
		return
	}
	title, body, status := current.Title, current.Body, current.Status
	favorite, archived := current.Favorite, current.Archived
	if req.Title != nil {
		title = strings.TrimSpace(*req.Title)
	}
	if req.Body != nil {
		body = *req.Body
	}
	if req.Status != nil {
		if !validStatus(*req.Status) {
			s.fail(w, r, http.StatusBadRequest, "invalid_status", "unknown status")
			return
		}
		status = *req.Status
	}
	if req.Favorite != nil {
		favorite = *req.Favorite
	}
	if req.Archived != nil {
		archived = *req.Archived
	}
	if len([]rune(title)) > 300 || len([]rune(body)) > 200_000 {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "title or body is too long")
		return
	}
	updated, err := s.store.UpdateIdea(r.Context(), user.ID, id, title, body, status, favorite, archived)
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	// The answer replaces the cached idea in the app, so it must carry the
	// cover and image ids like a GET: otherwise they vanish after every save.
	if owner {
		if assets, err := s.store.Assets(r.Context(), user.ID, id); err == nil {
			setCover(&updated, imageIDs(assets))
		}
	} else if assets, err := s.store.SharedAssets(r.Context(), id); err == nil {
		setCover(&updated, sharedImageIDs(assets))
	}
	writeJSON(w, http.StatusOK, map[string]any{"idea": updated})
}

func (s *Server) deleteIdea(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	id := r.PathValue("id")
	assets, err := s.store.Assets(r.Context(), user.ID, id)
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	if err := s.store.DeleteIdea(r.Context(), user.ID, id); err != nil {
		s.failStore(w, r, err)
		return
	}
	for _, a := range assets {
		refs, err := s.store.AssetRefs(r.Context(), a.StoredName)
		if err == nil && refs == 0 {
			s.media.Remove(a.StoredName)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

type tagsRequest struct {
	Tags []string `json:"tags"`
}

func (s *Server) setTags(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	id := r.PathValue("id")
	var req tagsRequest
	if !s.decode(w, r, &req) {
		return
	}
	if len(req.Tags) > 20 {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "at most 20 tags")
		return
	}
	for _, t := range req.Tags {
		if len([]rune(t)) > 50 {
			s.fail(w, r, http.StatusBadRequest, "invalid_input", "tag is too long")
			return
		}
	}
	if err := s.store.SetTags(r.Context(), user.ID, id, req.Tags); err != nil {
		s.failStore(w, r, err)
		return
	}
	if err := s.store.ReindexIdea(r.Context(), id); err != nil {
		s.internal(w, r, err)
		return
	}
	tags, err := s.store.Tags(r.Context(), user.ID)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tags": tags})
}

func (s *Server) listTags(w http.ResponseWriter, r *http.Request) {
	tags, err := s.store.Tags(r.Context(), session(r).User.ID)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tags": tags})
}

type grantRequest struct {
	Email string `json:"email"`
	// Capability is "read", "comment" or "edit"; empty means read.
	Capability string `json:"capability"`
}

// listGrants returns the grants of one idea to its owner. Readers and other
// accounts get the same 404 as for the idea itself.
func (s *Server) listGrants(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	id := r.PathValue("id")
	if _, err := s.store.GetIdea(r.Context(), user.ID, id); err != nil {
		s.failStore(w, r, err)
		return
	}
	grants, err := s.store.Grants(r.Context(), user.ID, id)
	if err != nil {
		s.internal(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"grants": grants})
}

func (s *Server) createGrant(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	id := r.PathValue("id")
	var req grantRequest
	if !s.decode(w, r, &req) {
		return
	}
	email := strings.ToLower(strings.TrimSpace(req.Email))
	if email == "" {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "email is required")
		return
	}
	capability := store.CapabilityRead
	if raw := strings.ToLower(strings.TrimSpace(req.Capability)); raw != "" {
		parsed, ok := store.ParseCapability(raw)
		if !ok {
			s.fail(w, r, http.StatusBadRequest, "invalid_capability", "capability must be read, comment or edit")
			return
		}
		capability = parsed
	}
	if _, err := s.store.GetIdea(r.Context(), user.ID, id); err != nil {
		s.failStore(w, r, err)
		return
	}
	grantee, err := s.store.UserByEmail(r.Context(), email)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrNotFound):
			s.fail(w, r, http.StatusNotFound, "unknown_user", "no account with this email")
		case errors.Is(err, store.ErrAmbiguousEmail):
			s.fail(w, r, http.StatusConflict, "ambiguous_user", "several accounts use this email")
		default:
			s.internal(w, r, err)
		}
		return
	}
	if err := s.store.Grant(r.Context(), user.ID, id, grantee.ID, capability); err != nil {
		s.failStore(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{
		"user_id": grantee.ID, "email": grantee.Email, "capability": string(capability),
	})
}

func (s *Server) revokeGrant(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	id := r.PathValue("id")
	grantee := r.PathValue("userID")
	if _, err := s.store.GetIdea(r.Context(), user.ID, id); err != nil {
		s.failStore(w, r, err)
		return
	}
	if err := s.store.RevokeGrant(r.Context(), user.ID, id, grantee); err != nil {
		s.failStore(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type personLinkRequest struct {
	Note string `json:"note"`
}

func (s *Server) addPersonLink(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	id := r.PathValue("id")
	var req personLinkRequest
	if !s.decode(w, r, &req) {
		return
	}
	note := strings.TrimSpace(req.Note)
	if note == "" || len([]rune(note)) > 500 {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "note must be 1 to 500 characters")
		return
	}
	if err := s.store.AddPersonLink(r.Context(), user.ID, id, note); err != nil {
		s.failStore(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"note": note})
}

type commentRequest struct {
	Raw    string `json:"raw"`
	Take   string `json:"take"`
	Change string `json:"change"`
	Avoid  string `json:"avoid"`
}

func (s *Server) commentAsset(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	ideaID := r.PathValue("id")
	assetID := r.PathValue("assetID")
	var req commentRequest
	if !s.decode(w, r, &req) {
		return
	}
	if len([]rune(req.Raw)) > 2000 || len([]rune(req.Take)) > 1000 ||
		len([]rune(req.Change)) > 1000 || len([]rune(req.Avoid)) > 1000 {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "comment is too long")
		return
	}
	if err := s.store.UpdateAssetComment(r.Context(), user.ID, ideaID, assetID, req.Raw, req.Take, req.Change, req.Avoid); err != nil {
		s.failStore(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"raw": req.Raw, "take": req.Take, "change": req.Change, "avoid": req.Avoid})
}

type ideaCommentRequest struct {
	Body string `json:"body"`
}

// listIdeaComments serves the collaboration discussion to every granted
// capability; accounts without access get the same 404 as for the idea.
func (s *Server) listIdeaComments(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	id := r.PathValue("id")
	comments, err := s.store.IdeaComments(r.Context(), user.ID, id)
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"idea_comments": comments})
}

// addIdeaComment needs at least comment access. A read-only grant is refused,
// so the server never trusts the visible composer alone.
func (s *Server) addIdeaComment(w http.ResponseWriter, r *http.Request) {
	user := session(r).User
	id := r.PathValue("id")
	var req ideaCommentRequest
	if !s.decode(w, r, &req) {
		return
	}
	body := strings.TrimSpace(req.Body)
	if body == "" || len([]rune(body)) > 4000 {
		s.fail(w, r, http.StatusBadRequest, "invalid_input", "comment must be 1 to 4000 characters")
		return
	}
	comment, err := s.store.AddIdeaComment(r.Context(), user.ID, id, body)
	if err != nil {
		s.failStore(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"comment": comment})
}
