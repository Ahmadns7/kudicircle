package app

// Story controls: audience (public/friends/close friends/only me),
// reactions, DM replies, per-user story mute, close-friends list, and
// profile highlights. Additive schema only.

import (
	"net/http"
	"strconv"
	"strings"
)

var storyBgColors = map[string]bool{
	"": true, "amber": true, "orange": true, "rose": true, "violet": true,
	"blue": true, "teal": true, "green": true, "slate": true, "black": true,
}

var storyReactionKinds = map[string]bool{
	"love": true, "haha": true, "wow": true, "sad": true, "fire": true, "clap": true,
}

func validStoryAudience(a string) bool {
	return a == "public" || a == "friends" || a == "close_friends" || a == "only_me"
}

func (s *Server) migrateStories() error {
	s.addColumn("stories", "audience", "TEXT NOT NULL DEFAULT 'public'")
	s.addColumn("stories", "bg_color", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("stories", "caption", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("stories", "is_highlight", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("stories", "highlight_title", "TEXT NOT NULL DEFAULT ''")
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS story_reactions(
  story_id INTEGER NOT NULL REFERENCES stories(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(story_id,user_id)
);
CREATE TABLE IF NOT EXISTS story_mutes(
  muter_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  muted_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(muter_id,muted_id),
  CHECK(muter_id <> muted_id)
);
CREATE TABLE IF NOT EXISTS close_friends(
  owner_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  friend_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(owner_id,friend_id),
  CHECK(owner_id <> friend_id)
);
CREATE INDEX IF NOT EXISTS idx_stories_highlight ON stories(author_id,is_highlight,id DESC);
CREATE INDEX IF NOT EXISTS idx_story_reactions_story ON story_reactions(story_id);`)
	return err
}

func (s *Server) registerStoryRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/stories/{id}/react", s.requireAuth(s.reactStory))
	mux.HandleFunc("POST /api/stories/{id}/reply", s.requireAuth(s.replyStory))
	mux.HandleFunc("PATCH /api/stories/{id}", s.requireAuth(s.patchStory))
	mux.HandleFunc("POST /api/story-mutes/{userId}", s.requireAuth(s.toggleStoryMute))
	mux.HandleFunc("GET /api/close-friends", s.requireAuth(s.listCloseFriends))
	mux.HandleFunc("PUT /api/close-friends", s.requireAuth(s.putCloseFriends))
	mux.HandleFunc("GET /api/users/{id}/highlights", s.requireAuth(s.listHighlights))
}

// storyAccess returns author/audience and whether viewer may see the
// story. Expired stories are visible only when saved as highlights.
func (s *Server) storyAccess(viewer *User, storyID int64) (authorID int64, audience string, ok bool) {
	var expired, highlight int
	err := s.db.QueryRow(`SELECT author_id,audience,
		(expires_at<=datetime('now')),is_highlight FROM stories WHERE id=?`, storyID).
		Scan(&authorID, &audience, &expired, &highlight)
	if err != nil {
		return 0, "", false
	}
	if expired == 1 && highlight == 0 && authorID != viewer.ID {
		return authorID, audience, false
	}
	if authorID == viewer.ID {
		return authorID, audience, true
	}
	if s.eitherBlocked(viewer.ID, authorID) {
		return authorID, audience, false
	}
	switch audience {
	case "public":
		return authorID, audience, true
	case "friends":
		return authorID, audience, s.friendStatus(viewer.ID, authorID) == "accepted"
	case "close_friends":
		var n int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM close_friends WHERE owner_id=? AND friend_id=?`,
			authorID, viewer.ID).Scan(&n)
		return authorID, audience, n > 0
	}
	return authorID, audience, false
}

const storyCols = `st.id,st.author_id,u.name,u.avatar_url,u.username,st.body,st.image_url,st.video_url,st.video_poster_url,
	st.created_at,st.expires_at,st.audience,st.bg_color,st.caption,st.is_highlight,st.highlight_title,
	EXISTS(SELECT 1 FROM story_views v WHERE v.story_id=st.id AND v.user_id=?),
	(SELECT COUNT(*) FROM story_views v WHERE v.story_id=st.id)`

func scanStory(rows interface{ Scan(...any) error }) (Story, error) {
	var st Story
	var viewed, highlight int
	err := rows.Scan(&st.ID, &st.AuthorID, &st.Author, &st.AuthorAvatar, &st.Username, &st.Body,
		&st.ImageURL, &st.VideoURL, &st.VideoPosterURL, &st.CreatedAt, &st.ExpiresAt, &st.Audience, &st.BgColor, &st.Caption,
		&highlight, &st.HighlightTitle, &viewed, &st.Views)
	st.Viewed = viewed == 1
	st.IsHighlight = highlight == 1
	return st, err
}

func (s *Server) enrichStories(stories []Story, viewer *User) {
	for i := range stories {
		st := &stories[i]
		st.Reactions = map[string]int{}
		if rows, err := s.db.Query(`SELECT kind,COUNT(*) FROM story_reactions WHERE story_id=? GROUP BY kind`, st.ID); err == nil {
			for rows.Next() {
				var kind string
				var n int
				if rows.Scan(&kind, &n) == nil {
					st.Reactions[kind] = n
				}
			}
			rows.Close()
		}
		_ = s.db.QueryRow(`SELECT kind FROM story_reactions WHERE story_id=? AND user_id=?`, st.ID, viewer.ID).Scan(&st.MyReaction)
		if st.AuthorID != viewer.ID {
			st.Views = 0 // view counts are for the author
		}
	}
}

func (s *Server) reactStory(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Kind string `json:"kind"`
	}
	if err := readJSON(r, &in); err != nil || !storyReactionKinds[in.Kind] {
		fail(w, 400, "invalid reaction")
		return
	}
	author, _, ok := s.storyAccess(user, id)
	if !ok || author == user.ID {
		fail(w, 404, "story not found")
		return
	}
	var existing string
	_ = s.db.QueryRow(`SELECT kind FROM story_reactions WHERE story_id=? AND user_id=?`, id, user.ID).Scan(&existing)
	if existing == in.Kind {
		_, _ = s.db.Exec(`DELETE FROM story_reactions WHERE story_id=? AND user_id=?`, id, user.ID)
		writeJSON(w, 200, map[string]any{"ok": true, "myReaction": ""})
		return
	}
	if _, err := s.db.Exec(`INSERT INTO story_reactions(story_id,user_id,kind) VALUES(?,?,?)
		ON CONFLICT(story_id,user_id) DO UPDATE SET kind=excluded.kind`, id, user.ID, in.Kind); err != nil {
		fail(w, 500, "could not react")
		return
	}
	_, _ = s.db.Exec(`INSERT OR IGNORE INTO story_views(story_id,user_id) VALUES(?,?)`, id, user.ID)
	s.notify(author, user.ID, "story_reaction", user.Name+" reacted to your story", id)
	writeJSON(w, 200, map[string]any{"ok": true, "myReaction": in.Kind})
}

func (s *Server) replyStory(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Body string `json:"body"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	in.Body = strings.TrimSpace(in.Body)
	if in.Body == "" || len(in.Body) > 1000 {
		fail(w, 400, "reply must be 1-1000 characters")
		return
	}
	author, _, ok := s.storyAccess(user, id)
	if !ok || author == user.ID {
		fail(w, 404, "story not found")
		return
	}
	if ok, why := s.canMessage(user.ID, author); !ok {
		fail(w, 403, why)
		return
	}
	if _, err := s.db.Exec(`INSERT INTO messages(from_id,to_id,body) VALUES(?,?,?)`,
		user.ID, author, "↩ Replied to your story: "+in.Body); err != nil {
		fail(w, 500, "could not send reply")
		return
	}
	_, _ = s.db.Exec(`INSERT OR IGNORE INTO story_views(story_id,user_id) VALUES(?,?)`, id, user.ID)
	s.notify(author, user.ID, "message", user.Name+" replied to your story", user.ID)
	writeJSON(w, 201, map[string]bool{"ok": true})
}

// patchStory: owner-only highlight toggle/title and audience change.
func (s *Server) patchStory(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		IsHighlight    *bool   `json:"isHighlight"`
		HighlightTitle *string `json:"highlightTitle"`
		Audience       *string `json:"audience"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	var author int64
	if err := s.db.QueryRow(`SELECT author_id FROM stories WHERE id=?`, id).Scan(&author); err != nil || author != user.ID {
		fail(w, 404, "story not found")
		return
	}
	if in.IsHighlight != nil {
		v := 0
		if *in.IsHighlight {
			v = 1
		}
		_, _ = s.db.Exec(`UPDATE stories SET is_highlight=? WHERE id=?`, v, id)
	}
	if in.HighlightTitle != nil {
		title := strings.TrimSpace(*in.HighlightTitle)
		if len(title) > 40 {
			fail(w, 400, "highlight title is too long")
			return
		}
		_, _ = s.db.Exec(`UPDATE stories SET highlight_title=? WHERE id=?`, title, id)
	}
	if in.Audience != nil {
		if !validStoryAudience(*in.Audience) {
			fail(w, 400, "invalid audience")
			return
		}
		_, _ = s.db.Exec(`UPDATE stories SET audience=? WHERE id=?`, *in.Audience, id)
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) toggleStoryMute(w http.ResponseWriter, r *http.Request, user *User) {
	other, _ := strconv.ParseInt(r.PathValue("userId"), 10, 64)
	if other == user.ID || other <= 0 {
		fail(w, 400, "invalid user")
		return
	}
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM story_mutes WHERE muter_id=? AND muted_id=?`, user.ID, other).Scan(&n)
	if n > 0 {
		_, _ = s.db.Exec(`DELETE FROM story_mutes WHERE muter_id=? AND muted_id=?`, user.ID, other)
		writeJSON(w, 200, map[string]any{"ok": true, "muted": false})
		return
	}
	if _, err := s.db.Exec(`INSERT INTO story_mutes(muter_id,muted_id) VALUES(?,?)`, user.ID, other); err != nil {
		fail(w, 404, "user not found")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "muted": true})
}

type closeFriendEntry struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Username string `json:"username"`
	Avatar   string `json:"avatarUrl"`
	Close    bool   `json:"close"`
}

func (s *Server) listCloseFriends(w http.ResponseWriter, r *http.Request, user *User) {
	rows, err := s.db.Query(`SELECT u.id,u.name,u.username,u.avatar_url,
		EXISTS(SELECT 1 FROM close_friends c WHERE c.owner_id=? AND c.friend_id=u.id)
		FROM friendships f JOIN users u ON u.id=CASE WHEN f.requester_id=? THEN f.addressee_id ELSE f.requester_id END
		WHERE f.status='accepted' AND (f.requester_id=? OR f.addressee_id=?) AND u.is_banned=0
		ORDER BY u.name LIMIT 200`, user.ID, user.ID, user.ID, user.ID)
	if err != nil {
		fail(w, 500, "could not load friends")
		return
	}
	defer rows.Close()
	out := []closeFriendEntry{}
	for rows.Next() {
		var e closeFriendEntry
		var closeFlag int
		if rows.Scan(&e.ID, &e.Name, &e.Username, &e.Avatar, &closeFlag) == nil {
			e.Close = closeFlag == 1
			out = append(out, e)
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) putCloseFriends(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		UserIDs []int64 `json:"userIds"`
	}
	if err := readJSON(r, &in); err != nil || len(in.UserIDs) > 100 {
		fail(w, 400, "invalid close friends list")
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not save")
		return
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM close_friends WHERE owner_id=?`, user.ID); err != nil {
		fail(w, 500, "could not save")
		return
	}
	for _, fid := range in.UserIDs {
		// Only accepted friends can be close friends.
		var n int
		_ = tx.QueryRow(`SELECT COUNT(*) FROM friendships WHERE status='accepted' AND
			((requester_id=? AND addressee_id=?) OR (requester_id=? AND addressee_id=?))`,
			user.ID, fid, fid, user.ID).Scan(&n)
		if n == 0 {
			continue
		}
		_, _ = tx.Exec(`INSERT OR IGNORE INTO close_friends(owner_id,friend_id) VALUES(?,?)`, user.ID, fid)
	}
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not save")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) listHighlights(w http.ResponseWriter, r *http.Request, user *User) {
	owner, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	rows, err := s.db.Query(`SELECT `+storyCols+`
		FROM stories st JOIN users u ON u.id=st.author_id
		WHERE st.author_id=? AND st.is_highlight=1 AND u.is_banned=0
		ORDER BY st.id DESC LIMIT 50`, user.ID, owner)
	if err != nil {
		fail(w, 500, "could not load highlights")
		return
	}
	defer rows.Close()
	out := []Story{}
	for rows.Next() {
		if st, err := scanStory(rows); err == nil {
			if _, _, ok := s.storyAccess(user, st.ID); ok {
				out = append(out, st)
			}
		}
	}
	s.enrichStories(out, user)
	writeJSON(w, 200, out)
}
