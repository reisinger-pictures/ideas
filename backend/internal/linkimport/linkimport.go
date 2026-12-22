// Package linkimport fetches a captured link with SSRF protection and imports
// its title and preview images. Only http(s) is allowed and every dialed IP is
// checked, including redirects and image URLs.
package linkimport

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/html"

	"github.com/reisinger-pictures/ideas/backend/internal/jobs"
	"github.com/reisinger-pictures/ideas/backend/internal/media"
	"github.com/reisinger-pictures/ideas/backend/internal/store"
)

var (
	// ErrBlocked is returned for non-public targets and non-http schemes.
	ErrBlocked = errors.New("target address is not allowed")
	// ErrTooLarge is returned when a response exceeds the configured budget.
	ErrTooLarge = errors.New("response too large")
)

type Image struct {
	URL  string
	Data []byte
}

type Result struct {
	URL    string
	Title  string
	Images []Image
}

type Fetcher struct {
	Timeout   time.Duration
	MaxHTML   int64
	MaxImages int
	MaxTotal  int64
	Client    *http.Client

	// checkURL is injectable in tests; production resolves and validates DNS.
	checkURL func(ctx context.Context, u *url.URL) error
}

func New() *Fetcher {
	f := &Fetcher{
		Timeout:   10 * time.Second,
		MaxHTML:   2 << 20,
		MaxImages: 5,
		MaxTotal:  20 << 20,
	}
	f.checkURL = checkPublicURL
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: controlAddress}
	f.Client = &http.Client{
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 10 * time.Second,
			MaxIdleConns:          4,
			DisableKeepAlives:     true,
		},
		Timeout: f.Timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return ErrBlocked
			}
			if f.checkURL != nil {
				return f.checkURL(req.Context(), req.URL)
			}
			return checkPublicURL(req.Context(), req.URL)
		},
	}
	return f
}

// Fetch downloads and parses one page. It never simulates a login.
func (f *Fetcher) Fetch(ctx context.Context, raw string) (Result, error) {
	if f.Client == nil {
		return Result{}, errors.New("link fetcher is not initialized")
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return Result{}, fmt.Errorf("invalid link: %w", ErrBlocked)
	}
	ctx, cancel := context.WithTimeout(ctx, f.timeout())
	defer cancel()
	if err := f.check(ctx, u); err != nil {
		return Result{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Result{}, err
	}
	req.Header.Set("User-Agent", "IdeasLinkPreview/1.0 (+https://github.com/reisinger-pictures/ideas)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	resp, err := f.Client.Do(req)
	if err != nil {
		return Result{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Result{}, fmt.Errorf("fetch link: status %d", resp.StatusCode)
	}
	ct := resp.Header.Get("Content-Type")
	if ct != "" && !strings.Contains(ct, "text/html") && !strings.Contains(ct, "application/xhtml") {
		return Result{}, fmt.Errorf("fetch link: unsupported content type %q", ct)
	}
	maxHTML := f.MaxHTML
	if maxHTML <= 0 {
		maxHTML = 2 << 20
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxHTML+1))
	if err != nil {
		return Result{}, err
	}
	if int64(len(body)) > maxHTML {
		return Result{}, ErrTooLarge
	}
	page := resp.Request.URL
	res := Result{URL: page.String()}
	title, imageURLs := parseHTML(body, page)
	res.Title = title

	maxImages := f.MaxImages
	if maxImages <= 0 {
		maxImages = 5
	}
	budget := f.MaxTotal
	if budget <= 0 {
		budget = 20 << 20
	}
	for _, imgURL := range imageURLs {
		if len(res.Images) >= maxImages || budget <= 0 {
			break
		}
		img, n, err := f.fetchImage(ctx, imgURL, budget)
		if err != nil {
			// A single broken image must not lose the whole link.
			continue
		}
		budget -= n
		res.Images = append(res.Images, img)
	}
	return res, nil
}

func (f *Fetcher) timeout() time.Duration {
	if f.Timeout > 0 {
		return f.Timeout
	}
	return 10 * time.Second
}

func (f *Fetcher) check(ctx context.Context, u *url.URL) error {
	if f.checkURL != nil {
		return f.checkURL(ctx, u)
	}
	return checkPublicURL(ctx, u)
}

func (f *Fetcher) fetchImage(ctx context.Context, imgURL string, budget int64) (Image, int64, error) {
	u, err := url.Parse(imgURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil {
		return Image{}, 0, ErrBlocked
	}
	if err := f.check(ctx, u); err != nil {
		return Image{}, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Image{}, 0, err
	}
	req.Header.Set("User-Agent", "IdeasLinkPreview/1.0")
	req.Header.Set("Accept", "image/jpeg,image/png,image/gif,image/webp")
	resp, err := f.Client.Do(req)
	if err != nil {
		return Image{}, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Image{}, 0, fmt.Errorf("fetch image: status %d", resp.StatusCode)
	}
	ct := strings.ToLower(strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0]))
	switch ct {
	case "image/jpeg", "image/png", "image/gif", "image/webp":
	default:
		return Image{}, 0, fmt.Errorf("fetch image: unsupported content type %q", ct)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, budget+1))
	if err != nil {
		return Image{}, 0, err
	}
	if int64(len(data)) > budget {
		return Image{}, 0, ErrTooLarge
	}
	return Image{URL: u.String(), Data: data}, int64(len(data)), nil
}

// parseHTML extracts the title and candidate image URLs, resolved against the
// page URL. Everything else (scripts, forms, frames) is discarded.
func parseHTML(body []byte, page *url.URL) (string, []string) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return "", nil
	}
	var title, ogTitle, twitterTitle string
	var images []string
	seen := map[string]bool{}
	addImage := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return
		}
		ref, err := url.Parse(raw)
		if err != nil {
			return
		}
		abs := page.ResolveReference(ref)
		if abs.Scheme != "http" && abs.Scheme != "https" {
			return
		}
		if seen[abs.String()] {
			return
		}
		seen[abs.String()] = true
		images = append(images, abs.String())
	}
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "title":
				if title == "" {
					title = strings.TrimSpace(textOf(n))
				}
			case "meta":
				var key, content string
				for _, a := range n.Attr {
					switch strings.ToLower(a.Key) {
					case "property", "name":
						key = strings.ToLower(a.Val)
					case "content":
						content = a.Val
					}
				}
				switch key {
				case "og:title":
					if ogTitle == "" {
						ogTitle = strings.TrimSpace(content)
					}
				case "twitter:title":
					if twitterTitle == "" {
						twitterTitle = strings.TrimSpace(content)
					}
				case "og:image", "og:image:url", "twitter:image", "twitter:image:src":
					addImage(content)
				}
			case "img":
				for _, a := range n.Attr {
					if strings.EqualFold(a.Key, "src") {
						addImage(a.Val)
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	switch {
	case ogTitle != "":
		title = ogTitle
	case title == "":
		title = twitterTitle
	}
	return title, images
}

func textOf(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

var blockedNets = blockedPrefixes()

func blockedPrefixes() []*net.IPNet {
	var out []*net.IPNet
	for _, s := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24",
		"198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
		"64:ff9b::/96", "2001:db8::/32",
	} {
		if _, n, err := net.ParseCIDR(s); err == nil {
			out = append(out, n)
		}
	}
	return out
}

// publicIP reports whether an address may be dialed by the link importer.
func publicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() {
		return false
	}
	for _, n := range blockedNets {
		if n.Contains(ip) {
			return false
		}
	}
	return true
}

func checkPublicURL(ctx context.Context, u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return ErrBlocked
	}
	host := u.Hostname()
	if host == "" {
		return ErrBlocked
	}
	if ip := net.ParseIP(host); ip != nil {
		if !publicIP(ip) {
			return ErrBlocked
		}
		return nil
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return err
	}
	if len(addrs) == 0 {
		return ErrBlocked
	}
	for _, a := range addrs {
		if !publicIP(a.IP) {
			return ErrBlocked
		}
	}
	return nil
}

// controlAddress checks the IP that is actually dialed. This closes the DNS
// rebinding window between resolution and connect.
func controlAddress(network, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return ErrBlocked
	}
	ip := net.ParseIP(host)
	if ip == nil || !publicIP(ip) {
		return ErrBlocked
	}
	return nil
}

// JobPayload is the link-import job input.
type JobPayload struct {
	IdeaID string `json:"idea_id"`
	URL    string `json:"url"`
}

// FetchMessage maps a fetch error to a short German hint. It deliberately
// drops addresses and other internals: the owner only needs to know what to do.
func FetchMessage(err error) string {
	switch {
	case errors.Is(err, ErrBlocked):
		return "Der Link darf nicht abgerufen werden."
	case errors.Is(err, ErrTooLarge):
		return "Die Seite ist zu groß."
	case errors.Is(err, context.DeadlineExceeded):
		return "Der Abruf hat zu lange gedauert."
	default:
		return "Der Link konnte nicht abgerufen werden."
	}
}

// isIcon filters favicons, logos and tracking pixels: an idea image is
// neither tiny on one side nor tiny in area.
func isIcon(width, height int) bool {
	if width <= 0 || height <= 0 {
		return true
	}
	return width < 96 || height < 96 || width*height < 20_000
}

// candidates turns fetched images into stored candidates: content-deduplicated,
// icon-filtered, with a cleaned preview for the picker.
func candidates(im *media.Importer, ownerID, ideaID, sourceID string, images []Image) []store.NewLinkCandidate {
	out := []store.NewLinkCandidate{}
	seen := map[string]bool{}
	for _, img := range images {
		preview, width, height, err := im.CleanPreview(img.Data)
		if err != nil || isIcon(width, height) {
			continue
		}
		sum := sha256.Sum256(img.Data)
		key := hex.EncodeToString(sum[:])
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, store.NewLinkCandidate{
			LinkCandidate: store.LinkCandidate{
				ID:        store.NewID("lcan_"),
				IdeaID:    ideaID,
				SourceID:  sourceID,
				URL:       img.URL,
				Bytes:     int64(len(img.Data)),
				Width:     width,
				Height:    height,
				CreatedAt: store.Now(),
			},
			OwnerID: ownerID,
			Data:    img.Data,
			Preview: preview,
		})
	}
	return out
}

// Handler stores the source first, then fetches the link and stages its images
// as candidates. The owner picks which candidates become assets; the source
// stays even when the fetch fails, so the captured link is never lost.
func Handler(f *Fetcher, st *store.Store, im *media.Importer) jobs.Handler {
	if f == nil {
		f = New()
	}
	return func(ctx context.Context, j store.Job) error {
		var p JobPayload
		if err := json.Unmarshal([]byte(j.Payload), &p); err != nil {
			return fmt.Errorf("invalid link-import payload: %w", err)
		}
		if p.IdeaID == "" || p.URL == "" {
			return errors.New("link-import payload needs idea_id and url")
		}
		if _, err := st.GetIdea(ctx, j.OwnerID, p.IdeaID); err != nil {
			return fmt.Errorf("link-import idea: %w", err)
		}
		sourceID, err := st.EnsureSource(ctx, p.IdeaID, p.URL)
		if err != nil {
			return err
		}
		if err := st.SetSourceStatus(ctx, sourceID, "running", ""); err != nil {
			return err
		}
		res, err := f.Fetch(ctx, p.URL)
		if err != nil {
			// A refused target cannot improve on retry: it shows at once and
			// ends the job. Other errors only show on the last attempt.
			if errors.Is(err, ErrBlocked) {
				_ = st.SetSourceStatus(ctx, sourceID, "error", FetchMessage(err))
				return fmt.Errorf("%w: %w", jobs.ErrPermanent, err)
			}
			if j.Attempts >= j.MaxAttempts {
				_ = st.SetSourceStatus(ctx, sourceID, "error", FetchMessage(err))
			}
			return err
		}
		if res.Title != "" {
			if err := st.UpdateSource(ctx, sourceID, res.Title); err != nil {
				return err
			}
		}
		if err := st.ReplaceLinkCandidates(ctx, sourceID, candidates(im, j.OwnerID, p.IdeaID, sourceID, res.Images)); err != nil {
			return err
		}
		return st.SetSourceStatus(ctx, sourceID, "ready", "")
	}
}

// ImageName derives a safe file name from a candidate URL.
func ImageName(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return "linkbild"
	}
	base := path.Base(u.Path)
	base = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-', r == '_':
			return r
		}
		return '-'
	}, base)
	base = strings.Trim(base, "-.")
	if base == "" || base == ".." {
		return "linkbild"
	}
	if len(base) > 120 {
		base = base[:120]
	}
	return base
}
