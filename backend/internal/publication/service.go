// Package publication freezes a board into an immutable snapshot, copies the
// cleaned derivatives it shows and resolves public share tokens.
package publication

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/reisinger-pictures/ideas/backend/internal/media"
	"github.com/reisinger-pictures/ideas/backend/internal/pdf"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

var (
	ErrRedAsset         = errors.New("a red marked asset cannot be published")
	ErrYellowUnapproved = errors.New("a yellow marked asset needs the owner's approval before it can be published")
	ErrBlockedAsset     = errors.New("a blocked asset cannot be published")
	ErrPasswordTooLong  = errors.New("password is too long")
)

// Snapshot is the immutable stand of a board at publish time.
type Snapshot struct {
	Version int    `json:"version"`
	Title   string `json:"title"`
	// Template is the board layout the owner chose; the guest page and the PDF
	// follow it.
	Template string `json:"template"`
	// Branding is the organisation mark frozen at publish time. Older
	// snapshots have none and keep the neutral page.
	Branding  *store.Branding `json:"branding,omitempty"`
	CreatedAt string          `json:"created_at"`
	// Intro and Outro are the owner's optional personal words on the guest
	// page, captured when the board is shared.
	Intro    string    `json:"intro,omitempty"`
	Outro    string    `json:"outro,omitempty"`
	Sections []Section `json:"sections"`
}

type Section struct {
	Title  string  `json:"title"`
	Kind   string  `json:"kind"`
	Blocks []Block `json:"blocks"`
}

type Block struct {
	Kind    string `json:"kind"`
	Text    string `json:"text,omitempty"`
	AssetID string `json:"asset_id,omitempty"`
	// Display carries the editor's per-block choice into the guest page.
	Display string `json:"display,omitempty"`
}

type Service struct {
	Store     *store.Store
	DataDir   string
	PublicURL string
}

type Result struct {
	Publication store.Publication
	Token       string
	URL         string
}

// Built is the rendered stand of a board plus the cleaned derivatives it
// shows. Building has no side effects: Publish persists it, the owner preview
// only renders it.
type Built struct {
	Snapshot    Snapshot
	Derivatives map[string]string
	Paths       map[string]string
}

func NewToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// HashToken is what the database stores: the plain token only exists in the
// share link.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Build renders the current board into an immutable snapshot without writing
// anything. Publish and the owner preview share it, so the preview shows
// exactly what a later publication would contain.
func (s *Service) Build(ctx context.Context, ownerID, boardID, intro, outro string) (Built, error) {
	board, err := s.Store.Board(ctx, ownerID, boardID)
	if err != nil {
		return Built{}, err
	}
	branding, err := s.Store.BrandingForUser(ctx, ownerID)
	if err != nil {
		return Built{}, err
	}
	built := Built{
		Snapshot: Snapshot{
			Version:   1,
			Title:     board.Title,
			Template:  board.Template,
			CreatedAt: store.Now(),
			Intro:     intro,
			Outro:     outro,
		},
		Derivatives: map[string]string{},
		Paths:       map[string]string{},
	}
	if !branding.IsZero() {
		built.Snapshot.Branding = &branding
	}
	for _, sec := range board.Sections {
		out := Section{Title: sec.Title, Kind: sec.Kind}
		// addImage freezes one picture of the stand. A red mark blocks the whole
		// publication, an unapproved yellow one asks the owner to look first,
		// and a missing picture is skipped instead of failing the share.
		addImage := func(assetID, caption, display string) error {
			if assetID == "" {
				return nil
			}
			a, err := s.Store.Asset(ctx, ownerID, assetID)
			if err != nil {
				return nil
			}
			if a.Kind != "image" {
				return nil
			}
			if a.Red {
				return ErrRedAsset
			}
			if a.Yellow && !a.YellowApproved {
				return ErrYellowUnapproved
			}
			derivative := media.PreviewName(a.StoredName)
			src := media.PreviewPath(s.DataDir, a.StoredName)
			if _, err := os.Stat(src); err != nil {
				return nil
			}
			out.Blocks = append(out.Blocks, Block{Kind: "image", AssetID: a.ID, Text: caption, Display: display})
			built.Derivatives[a.ID] = derivative
			built.Paths[a.ID] = src
			return nil
		}
		for _, b := range sec.Blocks {
			// "Nur Text" hides the picture and keeps the caption.
			if b.Display == "text" {
				if strings.TrimSpace(b.Text) != "" {
					out.Blocks = append(out.Blocks, Block{Kind: "text", Text: b.Text})
				}
				continue
			}
			switch b.Kind {
			case "text":
				if strings.TrimSpace(b.Text) == "" {
					continue
				}
				out.Blocks = append(out.Blocks, Block{Kind: "text", Text: b.Text})
			case "link":
				// The guest page shows the captured link as its source line.
				if strings.TrimSpace(b.Text) == "" {
					continue
				}
				out.Blocks = append(out.Blocks, Block{Kind: "text", Text: b.Text})
			case "gallery":
				ids := b.AssetIDs
				if len(ids) == 0 && b.AssetID != "" {
					ids = []string{b.AssetID}
				}
				for i, id := range ids {
					caption := ""
					if i == 0 {
						caption = b.Text
					}
					if err := addImage(id, caption, "gallery"); err != nil {
						return Built{}, err
					}
				}
			case "image":
				if err := addImage(b.AssetID, b.Text, b.Display); err != nil {
					return Built{}, err
				}
			}
		}
		built.Snapshot.Sections = append(built.Snapshot.Sections, out)
	}
	return built, nil
}

// Publish freezes the board, copies every shown derivative and creates the
// share link. The returned token is shown once and never stored.
func (s *Service) Publish(ctx context.Context, ownerID, boardID, password string, expiresAt time.Time, intro, outro string) (Result, error) {
	if len(password) > 72 {
		return Result{}, ErrPasswordTooLong
	}
	built, err := s.Build(ctx, ownerID, boardID, intro, outro)
	if err != nil {
		return Result{}, err
	}
	snapshot := built.Snapshot
	derivatives := built.Derivatives
	paths := built.Paths
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return Result{}, err
	}

	passwordHash := ""
	if password != "" {
		h, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
		if err != nil {
			return Result{}, err
		}
		passwordHash = string(h)
	}
	expires := ""
	if !expiresAt.IsZero() {
		expires = store.FormatTime(expiresAt)
	}

	pubID := store.NewID("pub_")
	pubDir := filepath.Join(s.DataDir, "media", "pub", pubID)
	if err := os.MkdirAll(pubDir, 0o750); err != nil {
		return Result{}, err
	}
	cleanup := func() { _ = os.RemoveAll(pubDir) }
	for assetID, derivative := range derivatives {
		if err := copyFile(filepath.Join(pubDir, derivative), paths[assetID]); err != nil {
			cleanup()
			return Result{}, err
		}
	}

	p, err := s.Store.CreatePublication(ctx, pubID, ownerID, boardID, string(raw), passwordHash, expires, derivatives)
	if err != nil {
		cleanup()
		if errors.Is(err, store.ErrRedAsset) {
			return Result{}, ErrRedAsset
		}
		if errors.Is(err, store.ErrAssetBlocked) {
			return Result{}, ErrBlockedAsset
		}
		return Result{}, err
	}
	// Race check: a mark may have landed between the check above and the
	// snapshot commit. The public handler repeats this on every request.
	if blocked, err := s.Store.PublicationBlocked(ctx, p.ID); err != nil || blocked {
		_ = s.Store.RevokePublication(ctx, ownerID, p.ID)
		cleanup()
		if err != nil {
			return Result{}, err
		}
		return Result{}, ErrBlockedAsset
	}

	token, err := NewToken()
	if err != nil {
		_ = s.Store.RevokePublication(ctx, ownerID, p.ID)
		cleanup()
		return Result{}, err
	}
	if _, err := s.Store.CreateShareLink(ctx, ownerID, p.ID, HashToken(token)); err != nil {
		_ = s.Store.RevokePublication(ctx, ownerID, p.ID)
		cleanup()
		return Result{}, err
	}
	return Result{
		Publication: p,
		Token:       token,
		URL:         strings.TrimRight(s.PublicURL, "/") + "/p/" + token,
	}, nil
}

// Invitation is a personal guest link of one publication. The token is shown
// once, like the share token; only its hash is stored.
type Invitation struct {
	Invitation store.Invitation `json:"invitation"`
	Token      string           `json:"token"`
	URL        string           `json:"url"`
}

// Invite creates a recipient record for a publication the owner owns. The
// invitation is a server-side identity, not just a copy of the share link:
// every guest request is resolved through it.
func (s *Service) Invite(ctx context.Context, ownerID, publicationID, email, name string) (Invitation, error) {
	p, err := s.Store.Publication(ctx, ownerID, publicationID)
	if err != nil {
		return Invitation{}, err
	}
	if p.RevokedAt != "" || store.PublicationExpired(p.ExpiresAt, time.Now()) {
		return Invitation{}, store.ErrNotFound
	}
	token, err := NewToken()
	if err != nil {
		return Invitation{}, err
	}
	inv, err := s.Store.CreateInvitation(ctx, ownerID, publicationID, HashToken(token), email, name)
	if err != nil {
		return Invitation{}, err
	}
	return Invitation{
		Invitation: inv,
		Token:      token,
		URL:        strings.TrimRight(s.PublicURL, "/") + "/i/" + token,
	}, nil
}

// ResolveInvitation verifies a personal invitation token against the stored
// recipient and the still active stand.
func (s *Service) ResolveInvitation(ctx context.Context, token string) (store.Invitation, store.Publication, error) {
	if strings.TrimSpace(token) == "" {
		return store.Invitation{}, store.Publication{}, store.ErrNotFound
	}
	return s.Store.InvitationByToken(ctx, HashToken(token))
}

// Resolve checks token, revocation, expiry and the current block status
// (red, or yellow without approval).
func (s *Service) Resolve(ctx context.Context, token string) (store.Publication, Snapshot, error) {
	if strings.TrimSpace(token) == "" {
		return store.Publication{}, Snapshot{}, store.ErrNotFound
	}
	p, err := s.Store.PublicationByToken(ctx, HashToken(token))
	if err != nil {
		return store.Publication{}, Snapshot{}, err
	}
	var snap Snapshot
	if err := json.Unmarshal([]byte(p.Snapshot), &snap); err != nil {
		return store.Publication{}, Snapshot{}, fmt.Errorf("invalid publication snapshot: %w", err)
	}
	return p, snap, nil
}

// MediaPath maps a derivative of a publication to its file. Only base names
// are accepted, so a token can never escape the publication directory.
func (s *Service) MediaPath(publicationID, derivative string) (string, error) {
	name := filepath.Base(derivative)
	if derivative == "" || name != derivative || name == "." || name == ".." {
		return "", store.ErrNotFound
	}
	return filepath.Join(s.DataDir, "media", "pub", publicationID, name), nil
}

// PDFOptions selects a print variant. The zero value is the historical A4
// portrait document, so existing links keep their exact output.
type PDFOptions struct {
	// Format is "a4" (default), "a5" or "letter".
	Format string
	// Landscape rotates the page.
	Landscape bool
}

// PDF renders the snapshot through the shared PDF layout.
func (s *Service) PDF(ctx context.Context, p store.Publication, snap Snapshot) ([]byte, error) {
	return s.PDFVariant(ctx, p, snap, PDFOptions{})
}

// PDFVariant renders a snapshot in a chosen print format.
func (s *Service) PDFVariant(ctx context.Context, p store.Publication, snap Snapshot, opts PDFOptions) ([]byte, error) {
	rows, err := s.Store.PublicationAssets(ctx, p.ID)
	if err != nil {
		return nil, err
	}
	derivative := map[string]string{}
	for _, row := range rows {
		derivative[row.AssetID] = row.DerivativeName
	}
	return renderPDF(snap, opts, func(assetID string) (string, bool) {
		name, ok := derivative[assetID]
		if !ok {
			return "", false
		}
		path, err := s.MediaPath(p.ID, name)
		if err != nil {
			return "", false
		}
		return path, true
	})
}

// PreviewPDF renders a built stand straight from the owner's cleaned preview
// files. Nothing is persisted and no publication directory is involved.
func (s *Service) PreviewPDF(b Built) ([]byte, error) {
	return s.PreviewPDFVariant(b, PDFOptions{})
}

// PreviewPDFVariant is PreviewPDF for a chosen print format.
func (s *Service) PreviewPDFVariant(b Built, opts PDFOptions) ([]byte, error) {
	return renderPDF(b.Snapshot, opts, func(assetID string) (string, bool) {
		path, ok := b.Paths[assetID]
		return path, ok
	})
}

func renderPDF(snap Snapshot, opts PDFOptions, imagePath func(assetID string) (string, bool)) ([]byte, error) {
	doc := pdf.Doc{
		Title:     snap.Title,
		Subtitle:  "Moodboard",
		Template:  snap.Template,
		Format:    opts.Format,
		Landscape: opts.Landscape,
		Stand:     snapshotDate(snap.CreatedAt),
		Intro:     snap.Intro,
		Outro:     snap.Outro,
	}
	if snap.Branding != nil {
		doc.Branding = pdf.Branding{
			Name:    snap.Branding.Name,
			Tagline: snap.Branding.Tagline,
			Accent:  snap.Branding.Accent,
		}
	}
	for _, sec := range snap.Sections {
		out := pdf.Section{Title: sec.Title}
		for _, b := range sec.Blocks {
			switch b.Kind {
			case "text":
				if strings.TrimSpace(b.Text) == "" {
					continue
				}
				out.Blocks = append(out.Blocks, pdf.Block{Text: b.Text})
			case "image":
				path, ok := imagePath(b.AssetID)
				if !ok {
					continue
				}
				out.Blocks = append(out.Blocks, pdf.Block{Image: &pdf.Image{Path: path, Caption: b.Text}})
			}
		}
		doc.Sections = append(doc.Sections, out)
	}
	var buf bytes.Buffer
	if err := pdf.Render(&buf, doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// snapshotDate keeps the day of the publish timestamp for the document head.
func snapshotDate(value string) string {
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t.Format("2006-01-02")
	}
	return value
}

// PDFForToken resolves a public token and renders its PDF.
func (s *Service) PDFForToken(ctx context.Context, token string) ([]byte, error) {
	return s.PDFForTokenVariant(ctx, token, PDFOptions{})
}

// PDFForTokenVariant resolves a public token and renders a print variant.
func (s *Service) PDFForTokenVariant(ctx context.Context, token string, opts PDFOptions) ([]byte, error) {
	p, snap, err := s.Resolve(ctx, token)
	if err != nil {
		return nil, err
	}
	return s.PDFVariant(ctx, p, snap, opts)
}

func copyFile(dst, src string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, io.LimitReader(in, 100<<20)); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
