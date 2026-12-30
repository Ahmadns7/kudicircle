package app

// Dynamic sitemap (item 1): fixed public routes plus public freelancer
// and service SEO pages. Test/banned/deactivated accounts excluded.

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"os"
	"strings"
)

func (s *Server) registerSitemapRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /sitemap.xml", s.sitemapXML)
}

func (s *Server) sitemapXML(w http.ResponseWriter, r *http.Request) {
	base := strings.TrimRight(os.Getenv("PUBLIC_BASE_URL"), "/")
	if base == "" {
		base = "https://kudicircle.qd.je"
	}
	type entry struct{ loc, freq, pri string }
	entries := []entry{
		{"/", "weekly", "1.0"}, {"/jobs", "daily", "0.9"},
		{"/freelancers", "daily", "0.9"}, {"/services", "daily", "0.9"},
		{"/verify", "monthly", "0.8"}, {"/privacy", "monthly", "0.5"},
		{"/terms", "monthly", "0.5"}, {"/signup", "monthly", "0.7"},
		{"/login", "monthly", "0.6"},
	}
	if rows, err := s.db.Query(`SELECT u.username FROM users u
		JOIN freelancer_profiles f ON f.user_id=u.id
		WHERE u.username<>'' AND u.is_banned=0 AND u.is_test=0 AND u.deactivated_at='' AND u.privacy_visibility='public' AND u.privacy_discoverable=1 AND u.email NOT LIKE '%@demo.kudicircle.local' AND u.username NOT LIKE 'demo\_%' ESCAPE '\'
		ORDER BY u.id LIMIT 1000`); err == nil {
		for rows.Next() {
			var username string
			if rows.Scan(&username) == nil && username != "" {
				entries = append(entries, entry{"/freelancers/" + username, "weekly", "0.8"})
			}
		}
		rows.Close()
	}
	if rows, err := s.db.Query(`SELECT sv.id FROM services sv
		JOIN users u ON u.id=sv.freelancer_id
		WHERE sv.status='active' AND u.is_banned=0 AND u.is_test=0 AND u.deactivated_at='' AND u.privacy_visibility='public' AND u.privacy_discoverable=1 AND u.email NOT LIKE '%@demo.kudicircle.local' AND u.username NOT LIKE 'demo\_%' ESCAPE '\'
		ORDER BY sv.id DESC LIMIT 1000`); err == nil {
		for rows.Next() {
			var id int64
			if rows.Scan(&id) == nil {
				entries = append(entries, entry{fmt.Sprintf("/services/%d", id), "weekly", "0.8"})
			}
		}
		rows.Close()
	}
	var b strings.Builder
	b.WriteString(xml.Header)
	b.WriteString(`<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` + "\n")
	for _, e := range entries {
		var loc strings.Builder
		_ = xml.EscapeText(&loc, []byte(base+e.loc))
		fmt.Fprintf(&b, "  <url><loc>%s</loc><changefreq>%s</changefreq><priority>%s</priority></url>\n", loc.String(), e.freq, e.pri)
	}
	b.WriteString("</urlset>\n")
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	_, _ = w.Write([]byte(b.String()))
}
