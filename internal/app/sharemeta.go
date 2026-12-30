package app

// Share-preview pages: server-rendered Open Graph / Twitter Card meta for
// job, service, profile and referral-invite links, injected into the SPA
// shell (web/dist/index.html) so WhatsApp/Telegram/X render a rich card
// when a link is pasted. The SPA itself routes /share/... deep links to
// the right view once it boots (see App.tsx).
//
// Routes (registered from registerOnboardingRoutes):
//   GET /share/jobs/{id}        open job, client in good standing
//   GET /share/services/{id}    active service, freelancer in good standing
//   GET /share/profile/{who}    public profile; {who} is a username or id
//   GET /{$}                    root; ?ref=CODE personalises the invite card
//
// Privacy: only data that is already public to the marketplace is ever
// put in a card — never email addresses, never private/friends-only
// profiles, never banned or deactivated accounts, never closed jobs or
// paused services. Anything ineligible (including "does not exist")
// falls back to the generic KudiCircle card with a 200, so the response
// does not reveal whether a private entity exists. All injected values
// are HTML-escaped; image URLs are allowlisted to same-origin upload/icon
// paths or absolute http(s) URLs.

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

func (s *Server) registerShareRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /share/jobs/{id}", s.shareJobPage)
	mux.HandleFunc("GET /share/services/{id}", s.shareServicePage)
	mux.HandleFunc("GET /share/profile/{who}", s.shareProfilePage)
	// Root goes through here so ?ref=CODE invite links get a personalised
	// card; without a (valid, public) ref it serves the plain shell.
	mux.HandleFunc("GET /{$}", s.shareRootPage)
	for path, meta := range seoPages {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			m := s.defaultShareMeta(r, r.URL.Path)
			m.Title, m.Description = meta[0], meta[1]
			s.serveIndexWithMeta(w, r, m)
		})
	}
}

var seoPages = map[string][2]string{
	"/jobs":        {"Freelance Jobs in Nigeria — KudiCircle", "Find freelance jobs in Nigeria and get paid safely with escrow. Nemi aikin freelance a Najeriya, karbi kudinka cikin aminci da escrow a KudiCircle."},
	"/freelancers": {"Hire Freelancers in Nigeria — KudiCircle", "Hire trusted Nigerian freelancers — designers, developers, writers and more — with escrow protection. Dauki ma'aikatan freelance na Hausa da Najeriya a KudiCircle."},
	"/services":    {"Freelance Services in Nigeria — KudiCircle", "Buy freelance services in Nigeria with escrow-protected payment via Paystack. Sayi ayyukan freelance cikin aminci a KudiCircle."},
	"/signup":      {"Join KudiCircle — Free Freelancing Marketplace", "Create a free KudiCircle account to find jobs, hire freelancers and use an escrow wallet. Bude asusu kyauta a KudiCircle."},
	"/login":       {"Log in — KudiCircle", "Log in to KudiCircle: freelance jobs, marketplace, social feed and escrow wallet."},
	"/privacy":     {"Privacy Policy — KudiCircle", "KudiCircle by MercuReal Tech Solutions privacy policy: what we collect, sign-in providers, live Paystack money, your controls. Manufar sirri ta KudiCircle."},
	"/terms":       {"Terms of Use — KudiCircle", "KudiCircle terms of use: live Paystack wallet, escrow and cash-out fees, disputes, Nigeria law. Sharuɗɗan amfani na KudiCircle."},
}

type shareMeta struct {
	Title       string
	Description string
	Image       string // absolute URL
	URL         string // absolute canonical/share URL
}

const (
	shareDefaultTitle = "KudiCircle — Freelance Jobs, Hire Freelancers & Escrow in Nigeria"
	shareDefaultDesc  = "KudiCircle is Nigeria's social + freelancing marketplace: find freelance jobs, hire freelancers, sell services and get paid safely with escrow wallet via Paystack. Dandalin aikin freelance na Hausa — nemi aiki, dauki ma'aikaci, karbi kudi cikin aminci."
)

func (s *Server) defaultShareMeta(r *http.Request, path string) shareMeta {
	base := s.baseURL(r)
	return shareMeta{
		Title:       shareDefaultTitle,
		Description: shareDefaultDesc,
		Image:       base + "/icons/icon-512.png",
		URL:         base + path,
	}
}

// --- handlers ---

func (s *Server) shareRootPage(w http.ResponseWriter, r *http.Request) {
	meta := s.defaultShareMeta(r, "/")
	if code := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("ref"))); code != "" && len(code) <= 32 {
		if m, ok := s.referralShareMeta(r, code); ok {
			meta = m
		}
	}
	s.serveIndexWithMeta(w, r, meta)
}

func (s *Server) referralShareMeta(r *http.Request, code string) (shareMeta, bool) {
	var name, avatar string
	err := s.db.QueryRow(`
SELECT name, avatar_url FROM users
WHERE referral_code=? AND is_banned=0 AND deactivated_at=''
  AND privacy_visibility='public'`, code).Scan(&name, &avatar)
	if err != nil {
		return shareMeta{}, false
	}
	base := s.baseURL(r)
	return shareMeta{
		Title: truncateRunes(name, 60) + " invited you to KudiCircle 🎁",
		Description: "Join KudiCircle with " + truncateRunes(name, 60) +
			"'s link and you both earn ₦500 after your first completed contract. " +
			"Social feed, freelancing marketplace and escrow wallet in one place.",
		Image: s.shareImageURL(r, avatar),
		URL:   base + "/?ref=" + url.QueryEscape(code),
	}, true
}

func (s *Server) shareJobPage(w http.ResponseWriter, r *http.Request) {
	meta := s.defaultShareMeta(r, r.URL.Path)
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err == nil && id > 0 {
		var title, desc, skillsJSON, client, avatar string
		var budgetKobo int64
		err := s.db.QueryRow(`
SELECT j.title, j.description, j.skills_json, j.budget_kobo, u.name, u.avatar_url
FROM jobs j JOIN users u ON u.id=j.client_id
WHERE j.id=? AND j.status='open' AND u.is_banned=0 AND u.deactivated_at=''`, id).
			Scan(&title, &desc, &skillsJSON, &budgetKobo, &client, &avatar)
		if err == nil {
			meta.Title = truncateRunes(title, 80) + " · " + formatNairaOG(budgetKobo) + " — KudiCircle Jobs"
			meta.Description = shareDescription(desc,
				"Budget "+formatNairaOG(budgetKobo)+" · posted by "+client+
					skillsSuffix(skillsJSON)+" · Apply on KudiCircle (escrow-protected).")
			meta.Image = s.shareImageURL(r, avatar)
		}
	}
	s.serveIndexWithMeta(w, r, meta)
}

func (s *Server) shareServicePage(w http.ResponseWriter, r *http.Request) {
	meta := s.defaultShareMeta(r, r.URL.Path)
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err == nil && id > 0 {
		var title, desc, skillsJSON, freelancer, avatar string
		var priceKobo int64
		var deliveryDays int
		err := s.db.QueryRow(`
SELECT sv.title, sv.description, sv.skills_json, sv.price_kobo, sv.delivery_days, u.name, u.avatar_url
FROM services sv JOIN users u ON u.id=sv.freelancer_id
WHERE sv.id=? AND sv.status='active' AND u.is_banned=0 AND u.deactivated_at=''`, id).
			Scan(&title, &desc, &skillsJSON, &priceKobo, &deliveryDays, &freelancer, &avatar)
		if err == nil {
			// Prefer the service's own first image over the avatar.
			image := avatar
			var first string
			if err := s.db.QueryRow(
				`SELECT image_url FROM service_images WHERE service_id=? ORDER BY sort,id LIMIT 1`,
				id).Scan(&first); err == nil && first != "" {
				image = first
			}
			meta.Title = truncateRunes(title, 80) + " · " + formatNairaOG(priceKobo) + " — KudiCircle Services"
			meta.Description = shareDescription(desc,
				formatNairaOG(priceKobo)+" · "+strconv.Itoa(deliveryDays)+"-day delivery · by "+freelancer+
					skillsSuffix(skillsJSON)+" · Hire on KudiCircle (escrow-protected).")
			meta.Image = s.shareImageURL(r, image)
		}
	}
	s.serveIndexWithMeta(w, r, meta)
}

func (s *Server) shareProfilePage(w http.ResponseWriter, r *http.Request) {
	meta := s.defaultShareMeta(r, r.URL.Path)
	who := strings.TrimSpace(strings.TrimPrefix(r.PathValue("who"), "@"))
	var name, username, bio, avatar string
	var headline sql.NullString
	// Public profiles only: friends/private visibility, banned and
	// deactivated accounts all fall through to the generic card.
	const cols = `SELECT u.name, u.username, u.bio, u.avatar_url, fp.headline
FROM users u LEFT JOIN freelancer_profiles fp ON fp.user_id=u.id
WHERE u.is_banned=0 AND u.deactivated_at='' AND u.privacy_visibility='public' AND `
	var err error
	if id, perr := strconv.ParseInt(who, 10, 64); perr == nil && id > 0 {
		err = s.db.QueryRow(cols+`u.id=?`, id).Scan(&name, &username, &bio, &avatar, &headline)
	} else {
		err = s.db.QueryRow(cols+`lower(u.username)=?`, strings.ToLower(who)).
			Scan(&name, &username, &bio, &avatar, &headline)
	}
	if err == nil {
		// Canonicalise to the username slug: numeric ids still resolve
		// (old links), but shared/canonical URLs don't advertise them.
		if username != "" {
			meta.URL = s.baseURL(r) + "/share/profile/" + url.PathEscape(username)
		}
		meta.Title = truncateRunes(name, 60)
		if username != "" {
			meta.Title += " (@" + username + ")"
		}
		meta.Title += " — KudiCircle"
		about := strings.TrimSpace(headline.String)
		if about == "" {
			about = strings.TrimSpace(bio)
		}
		meta.Description = shareDescription(about,
			"Find "+truncateRunes(name, 60)+" on KudiCircle — social circle, freelancing marketplace and escrow wallet.")
		meta.Image = s.shareImageURL(r, avatar)
	}
	s.serveIndexWithMeta(w, r, meta)
}

// --- meta helpers ---

// shareDescription leads with the entity's own text (collapsed and
// truncated) and always ends with the factual suffix; with no entity
// text the suffix stands alone.
func shareDescription(own, suffix string) string {
	own = truncateRunes(collapseSpace(own), 140)
	if own == "" {
		return suffix
	}
	return own + " — " + suffix
}

func skillsSuffix(skillsJSON string) string {
	skills := parseSkills(skillsJSON)
	if len(skills) == 0 {
		return ""
	}
	if len(skills) > 4 {
		skills = skills[:4]
	}
	return " · " + strings.Join(skills, ", ")
}

func collapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func truncateRunes(s string, max int) string {
	s = collapseSpace(s)
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return strings.TrimSpace(string(runes[:max])) + "…"
}

// formatNairaOG renders kobo as ₦1,234 (or ₦1,234.50 when there are
// leftover kobo) for share cards.
func formatNairaOG(kobo int64) string {
	neg := kobo < 0
	if neg {
		kobo = -kobo
	}
	naira, rem := kobo/100, kobo%100
	digits := strconv.FormatInt(naira, 10)
	var grouped strings.Builder
	for i, c := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			grouped.WriteByte(',')
		}
		grouped.WriteRune(c)
	}
	out := "₦" + grouped.String()
	if rem != 0 {
		out += fmt.Sprintf(".%02d", rem)
	}
	if neg {
		out = "-" + out
	}
	return out
}

// shareImageURL turns a stored image reference into an absolute URL for
// og:image. Only same-origin upload/icon paths and absolute http(s) URLs
// are allowed; anything else (data:, javascript:, protocol-relative,
// control characters) falls back to the app icon.
func (s *Server) shareImageURL(r *http.Request, raw string) string {
	base := s.baseURL(r)
	fallback := base + "/icons/icon-512.png"
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, " \t\r\n\"'<>`\\") {
		return fallback
	}
	if strings.HasPrefix(raw, "/uploads/") || strings.HasPrefix(raw, "/icons/") {
		return base + raw
	}
	if u, err := url.Parse(raw); err == nil &&
		(u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
		return raw
	}
	return fallback
}

// --- index injection ---

var (
	// Our own built index.html only: strip the static title/description/
	// canonical/OG/Twitter tags so the injected per-entity set is the
	// only one a crawler sees (duplicate og:title tags are resolved
	// unpredictably by scrapers).
	shareStripTitle     = regexp.MustCompile(`(?is)<title>.*?</title>`)
	shareStripMeta      = regexp.MustCompile(`(?i)<meta\s+(?:property="og:[^"]*"|name="(?:twitter:[^"]*|description)")\s+content="[^"]*"\s*/?>`)
	shareStripCanonical = regexp.MustCompile(`(?i)<link\s+rel="canonical"\s+href="[^"]*"\s*/?>`)
)

func injectShareMeta(index string, meta shareMeta) string {
	headEnd := strings.Index(strings.ToLower(index), "</head>")
	if headEnd < 0 {
		return index
	}
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString("<title>" + esc(meta.Title) + "</title>\n")
	b.WriteString(`<meta name="description" content="` + esc(meta.Description) + `" />` + "\n")
	b.WriteString(`<link rel="canonical" href="` + esc(meta.URL) + `" />` + "\n")
	b.WriteString(`<meta property="og:type" content="website" />` + "\n")
	b.WriteString(`<meta property="og:site_name" content="KudiCircle by MercuReal Tech Solutions" />` + "\n")
	b.WriteString(`<meta property="og:locale" content="en_NG" />` + "\n")
	b.WriteString(`<meta property="og:locale:alternate" content="ha_NG" />` + "\n")
	b.WriteString(`<meta property="og:title" content="` + esc(meta.Title) + `" />` + "\n")
	b.WriteString(`<meta property="og:description" content="` + esc(meta.Description) + `" />` + "\n")
	b.WriteString(`<meta property="og:url" content="` + esc(meta.URL) + `" />` + "\n")
	b.WriteString(`<meta property="og:image" content="` + esc(meta.Image) + `" />` + "\n")
	b.WriteString(`<meta property="og:image:alt" content="` + esc(meta.Title) + `" />` + "\n")
	b.WriteString(`<meta name="twitter:card" content="summary_large_image" />` + "\n")
	b.WriteString(`<meta name="twitter:title" content="` + esc(meta.Title) + `" />` + "\n")
	b.WriteString(`<meta name="twitter:description" content="` + esc(meta.Description) + `" />` + "\n")
	b.WriteString(`<meta name="twitter:image" content="` + esc(meta.Image) + `" />` + "\n")

	b.WriteString(`<script type="application/ld+json">{"@context":"https://schema.org","@type":"WebSite","name":"KudiCircle","url":"https://kudicircle.qd.je/","inLanguage":["en-NG","ha"],"publisher":{"@type":"Organization","name":"MercuReal Tech Solutions","sameAs":["https://t.me/KudiCircleJobs","https://github.com/Ahmadns7/kudicircle"]}}</script>` + "\n")
	stripped := shareStripTitle.ReplaceAllString(index, "")
	stripped = regexp.MustCompile(`(?is)<script type="application/ld\+json">.*?</script>`).ReplaceAllString(stripped, "")
	stripped = shareStripMeta.ReplaceAllString(stripped, "")
	stripped = shareStripCanonical.ReplaceAllString(stripped, "")
	headEnd = strings.Index(strings.ToLower(stripped), "</head>")
	if headEnd < 0 {
		return index
	}
	return stripped[:headEnd] + b.String() + stripped[headEnd:]
}

// serveIndexWithMeta serves the SPA shell with per-entity meta injected.
// no-cache (like index.html in hardening.go) so a profile/job that stops
// being public stops producing a rich card on the next scrape; an ETag
// over the exact bytes keeps revalidation cheap.
func (s *Server) serveIndexWithMeta(w http.ResponseWriter, r *http.Request, meta shareMeta) {
	raw, err := os.ReadFile(filepath.Join(s.webDir, "index.html"))
	if err != nil {
		fail(w, http.StatusNotFound, "not found")
		return
	}
	body := injectShareMeta(string(raw), meta)
	sum := sha256.Sum256([]byte(body))
	etag := `"` + hex.EncodeToString(sum[:16]) + `"`
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("ETag", etag)
	if ifNoneMatch(r, etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") && len(body) >= gzipMinBytes {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		_, _ = gz.Write([]byte(body))
		_ = gz.Close()
		h.Set("Content-Encoding", "gzip")
		h.Add("Vary", "Accept-Encoding")
		h.Set("Content-Length", strconv.Itoa(buf.Len()))
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(buf.Bytes())
		}
		return
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write([]byte(body))
	}
}
