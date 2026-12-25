package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func actSegments(t *testing.T, s *Server, admin bool) (int, map[string]map[string]any, string) {
	t.Helper()
	req := httptest.NewRequest("GET", "/api/admin/activation-segments", nil)
	rec := httptest.NewRecorder()
	s.adminActivationSegments(rec, req, &User{ID: 999999, IsAdmin: admin})
	raw := rec.Body.String()
	var body struct {
		Sending  string           `json:"sending"`
		Segments []map[string]any `json:"segments"`
	}
	_ = json.Unmarshal([]byte(raw), &body)
	byKey := map[string]map[string]any{}
	for _, seg := range body.Segments {
		byKey[seg["key"].(string)] = seg
	}
	return rec.Code, byKey, raw
}

func actUsernames(seg map[string]any) map[string][]any {
	out := map[string][]any{}
	users, _ := seg["users"].([]any)
	for _, u := range users {
		m := u.(map[string]any)
		reasons, _ := m["reasons"].([]any)
		out[m["username"].(string)] = reasons
	}
	return out
}

func actInsert(t *testing.T, s *Server, username, email string, verified, isTest, isBanned int,
	avatar, bio, lastSeen, created string) int64 {
	t.Helper()
	res, err := s.db.Exec(`INSERT INTO users(email,name,password_hash,username,email_verified,is_test,is_banned,avatar_url,bio,last_seen,created_at)
		VALUES(?,?, 'x', ?, ?, ?, ?, ?, ?, ?, ?)`,
		email, username, username, verified, isTest, isBanned, avatar, bio, lastSeen, created)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func TestActivationSegments(t *testing.T) {
	s, _ := newTestServer(t)
	// Non-admin forbidden.
	if code, _, _ := actSegments(t, s, false); code != http.StatusForbidden {
		t.Fatalf("non-admin code=%d want 403", code)
	}
	_, baseline, _ := actSegments(t, s, true)
	baseCount := func(key string) int { return int(baseline[key]["count"].(float64)) }

	// Incomplete: no avatar/bio/headline; unverified, seen recently.
	// (Timestamps are stamped by UPDATE below; actInsert takes raw
	// strings, so fixtures pass '' and set real times explicitly.)
	actInsert(t, s, "actincomplete", "actincomplete@gmail.com", 0, 0, 0, "", "", "", "")
	if _, err := s.db.Exec(`UPDATE users SET last_seen=datetime('now'),created_at=datetime('now')
		WHERE username='actincomplete'`); err != nil {
		t.Fatal(err)
	}
	// Verified, complete profile, no job activity.
	verifiedID := actInsert(t, s, "actverified", "actverified@gmail.com", 1, 0, 0,
		"/a.png", "I build things", "", "")
	if _, err := s.db.Exec(`UPDATE users SET last_seen=datetime('now'),created_at=datetime('now') WHERE id=?`, verifiedID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO freelancer_profiles(user_id,headline) VALUES(?,'Web developer')`, verifiedID); err != nil {
		t.Fatal(err)
	}
	// Dormant: complete, unverified, joined 30d ago, seen 20d ago.
	dormantID := actInsert(t, s, "actdormant", "actdormant@gmail.com", 0, 0, 0,
		"/a.png", "bio", "", "")
	if _, err := s.db.Exec(`UPDATE users SET last_seen=datetime('now','-20 days'),created_at=datetime('now','-30 days') WHERE id=?`, dormantID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO freelancer_profiles(user_id,headline) VALUES(?,'Designer')`, dormantID); err != nil {
		t.Fatal(err)
	}
	// Unknown last_seen: complete, unverified, old account.
	unknownID := actInsert(t, s, "actunknown", "actunknown@gmail.com", 0, 0, 0,
		"/a.png", "bio", "", "")
	if _, err := s.db.Exec(`UPDATE users SET last_seen='',created_at=datetime('now','-30 days') WHERE id=?`, unknownID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO freelancer_profiles(user_id,headline) VALUES(?,'Writer')`, unknownID); err != nil {
		t.Fatal(err)
	}
	// Excluded: test, demo-domain, banned — all incomplete.
	for _, ex := range []struct {
		username, email  string
		isTest, isBanned int
	}{
		{"acttestuser", "acttestuser@gmail.com", 1, 0},
		{"demo_actuser", "actdemo@demo.kudicircle.local", 0, 0},
		{"actbanned", "actbanned@gmail.com", 0, 1},
	} {
		id := actInsert(t, s, ex.username, ex.email, 1, ex.isTest, ex.isBanned, "", "", "", "")
		if _, err := s.db.Exec(`UPDATE users SET last_seen=datetime('now','-20 days'),created_at=datetime('now','-30 days') WHERE id=?`, id); err != nil {
			t.Fatal(err)
		}
	}

	code, segs, raw := actSegments(t, s, true)
	if code != 200 {
		t.Fatalf("admin code=%d body=%s", code, raw)
	}
	if !strings.Contains(raw, "nothing is sent") {
		t.Fatalf("response must state nothing is sent: %s", raw)
	}
	want := map[string]string{
		"incomplete_profile": "actincomplete",
		"verified_no_job":    "actverified",
		"dormant_14d":        "actdormant",
		"last_seen_unknown":  "actunknown",
	}
	for key, username := range want {
		seg, ok := segs[key]
		if !ok {
			t.Fatalf("missing segment %s", key)
		}
		if delta := int(seg["count"].(float64)) - baseCount(key); delta != 1 {
			t.Fatalf("segment %s count delta=%d want 1 (count=%v baseline=%d)",
				key, delta, seg["count"], baseCount(key))
		}
		users := actUsernames(seg)
		reasons, present := users[username]
		if !present {
			t.Fatalf("segment %s missing %s: %v", key, username, users)
		}
		if len(reasons) == 0 {
			t.Fatalf("segment %s user %s has no reasons", key, username)
		}
		for _, excluded := range []string{"acttestuser", "demo_actuser", "actbanned"} {
			if _, bad := users[excluded]; bad {
				t.Fatalf("segment %s includes excluded user %s", key, excluded)
			}
		}
		// Cap + draft copy EN/HA marked as draft.
		if n := len(seg["users"].([]any)); n > 50 {
			t.Fatalf("segment %s users=%d exceeds cap 50", key, n)
		}
		draft := seg["nudgeDraft"].(map[string]any)
		if draft["draft"] != true || draft["en"] == "" || draft["ha"] == "" {
			t.Fatalf("segment %s draft malformed: %v", key, draft)
		}
	}
	// Incomplete reasons name all three gaps.
	reasons := actUsernames(segs["incomplete_profile"])["actincomplete"]
	joined := ""
	for _, r := range reasons {
		joined += r.(string) + ","
	}
	for _, wantReason := range []string{"missing_avatar", "missing_bio", "missing_freelancer_headline"} {
		if !strings.Contains(joined, wantReason) {
			t.Fatalf("incomplete reasons %q missing %s", joined, wantReason)
		}
	}
	// Unknown segment is labelled unreliable.
	if label := segs["last_seen_unknown"]["label"].(string); !strings.Contains(label, "unreliable") {
		t.Fatalf("last_seen_unknown label=%q must say unreliable", label)
	}
	// Cross-segment isolation for our fixtures.
	if _, bad := actUsernames(segs["verified_no_job"])["actincomplete"]; bad {
		t.Fatal("unverified incomplete user in verified_no_job")
	}
	if _, bad := actUsernames(segs["dormant_14d"])["actunknown"]; bad {
		t.Fatal("unknown last_seen user in dormant_14d")
	}
}
