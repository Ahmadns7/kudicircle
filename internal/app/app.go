package app

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"golang.org/x/crypto/bcrypt"
)

type Server struct {
	db       *sql.DB
	webDir   string
	dataDir  string
	secure   bool
	demoMode bool
	// money-route rate limiting (in-memory; single-instance deployment)
	rateMu     sync.Mutex
	moneyHits  map[string][]time.Time
	authHits   map[string][]time.Time
	trustProxy bool
	// compressed static-asset cache (see hardening.go)
	gzipMu    sync.Mutex
	gzipCache map[string][]byte
	// response caches + thumbnail generation (see perf.go)
	cacheMu        sync.Mutex
	cacheGen       uint64
	landingBody    []byte
	landingETag    string
	landingGen     uint64
	landingExpires time.Time
	landingPrint   string // visibility fingerprint (perf.go)
	feedCache      map[string]feedCacheEntry
	thumbMu        sync.Mutex
	// Web Push (see growth.go). pushHTTPClient/pushAllowLocal are fields
	// so tests can substitute a local capture endpoint.
	pushHTTPClient    *http.Client
	pushAllowLocal    bool
	vapidPublic       []byte
	vapidPrivate      *ecdsa.PrivateKey
	vapidSubject      string
	pushMu            sync.Mutex
	pushDispatching   bool
	pushDispatchAgain bool
	// Telegram bot (see telegram.go). Token/secret from env only.
	telegramToken         string
	telegramSecret        string
	telegramAPIBase       string
	telegramHTTPClient    *http.Client
	telegramMu            sync.Mutex
	telegramDispatching   bool
	telegramDispatchAgain bool
	telegramSyncProcess   bool // tests only
}

type User struct {
	ID            int64  `json:"id"`
	Email         string `json:"email,omitempty"`
	Name          string `json:"name"`
	Bio           string `json:"bio"`
	Location      string `json:"location"`
	Status        string `json:"status"`
	AvatarURL     string `json:"avatarUrl"`
	Online        bool   `json:"online"`
	IsAdmin       bool   `json:"isAdmin"`
	StaffRole     string `json:"staffRole,omitempty"` // ''|moderator|admin|master (master.go); set on /api/me
	IsBanned      bool   `json:"isBanned,omitempty"`
	Friend        string `json:"friendStatus,omitempty"` // none|pending_out|pending_in|accepted|self
	Username      string `json:"username"`
	EmailVerified bool   `json:"emailVerified"`
	Followers     int    `json:"followers"`
	Following     int    `json:"following"`
	IsFollowing   bool   `json:"isFollowing"`
}

type Post struct {
	ID             int64          `json:"id"`
	AuthorID       int64          `json:"authorId"`
	Author         string         `json:"author"`
	AuthorAvatar   string         `json:"authorAvatar"`
	AuthorStatus   string         `json:"authorStatus"`
	Title          string         `json:"title"`
	Body           string         `json:"body"`
	Type           string         `json:"type"` // post|note
	ImageURL       string         `json:"imageUrl"`
	VideoURL       string         `json:"videoUrl"`
	VideoPosterURL string         `json:"videoPosterUrl"`
	GroupID        int64          `json:"groupId"`
	GroupName      string         `json:"groupName"`
	CreatedAt      string         `json:"createdAt"`
	Likes          int            `json:"likes"`
	Liked          bool           `json:"liked"`
	Saved          bool           `json:"saved"`
	Comments       int            `json:"comments"`
	AuthorUsername string         `json:"authorUsername"`
	Audience       string         `json:"audience"`
	EditedAt       string         `json:"editedAt,omitempty"`
	SharedPostID   int64          `json:"sharedPostId,omitempty"`
	SharedPost     *Post          `json:"sharedPost,omitempty"`
	Shares         int            `json:"shares"`
	Reactions      map[string]int `json:"reactions"`
	MyReaction     string         `json:"myReaction,omitempty"`
	Poll           *Poll          `json:"poll,omitempty"`
}

type Comment struct {
	ID           int64  `json:"id"`
	AuthorID     int64  `json:"authorId"`
	Author       string `json:"author"`
	AuthorAvatar string `json:"authorAvatar"`
	Username     string `json:"username"`
	ParentID     int64  `json:"parentId"`
	Body         string `json:"body"`
	CreatedAt    string `json:"createdAt"`
}

type Message struct {
	ID        int64  `json:"id"`
	FromID    int64  `json:"fromId"`
	ToID      int64  `json:"toId"`
	Body      string `json:"body"`
	CreatedAt string `json:"createdAt"`
}

type Group struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	OwnerID      int64  `json:"ownerId"`
	Owner        string `json:"owner"`
	Members      int    `json:"members"`
	Joined       bool   `json:"joined"`
	CreatedAt    string `json:"createdAt"`
	JoinApproval bool   `json:"joinApproval"`
	JoinPending  bool   `json:"joinPending"`
	MyRole       string `json:"myRole"`
}

type Notification struct {
	ID        int64  `json:"id"`
	Kind      string `json:"kind"`
	Text      string `json:"text"`
	ActorID   int64  `json:"actorId"`
	Actor     string `json:"actor"`
	RefID     int64  `json:"refId"`
	Read      bool   `json:"read"`
	CreatedAt string `json:"createdAt"`
}

type Shout struct {
	ID        int64  `json:"id"`
	AuthorID  int64  `json:"authorId"`
	Author    string `json:"author"`
	Body      string `json:"body"`
	CreatedAt string `json:"createdAt"`
}

func New() (*Server, error) { return newServer(true) }

// newServer builds the server and runs migrations. When honorSeedEnv is
// true, SEED_DEMO=true additionally seeds demo content (see seed.go);
// the `server -seed` path passes false and seeds explicitly exactly once.
func newServer(honorSeedEnv bool) (*Server, error) {
	dataDir := env("DATA_DIR", "./data")
	if err := os.MkdirAll(filepath.Join(dataDir, "uploads"), 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dataDir, "private_uploads"), 0o700); err != nil {
		return nil, err
	}
	// _txlock=immediate makes every sql.Tx start with BEGIN IMMEDIATE, so
	// money actions hold the write lock before checking balances/state.
	db, err := sql.Open("sqlite3", filepath.Join(dataDir, "circle.db")+"?_journal_mode=WAL&_foreign_keys=on&_busy_timeout=10000&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	// WAL allows concurrent readers; writers still serialize via
	// BEGIN IMMEDIATE + busy_timeout. A small pool stops one slow query
	// from stalling every request (observed live: captcha endpoint hung).
	db.SetMaxOpenConns(4)
	s := &Server{
		db: db, dataDir: dataDir,
		webDir:             env("WEB_DIR", "./web/dist"),
		secure:             os.Getenv("SECURE_COOKIES") == "true",
		demoMode:           os.Getenv("DEMO_MODE") == "true",
		moneyHits:          map[string][]time.Time{},
		authHits:           map[string][]time.Time{},
		trustProxy:         os.Getenv("TRUST_PROXY") == "true",
		pushHTTPClient:     &http.Client{Timeout: 10 * time.Second},
		telegramToken:      os.Getenv("TELEGRAM_BOT_TOKEN"),
		telegramSecret:     os.Getenv("TELEGRAM_WEBHOOK_SECRET"),
		telegramAPIBase:    env("TELEGRAM_API_BASE", "https://api.telegram.org"),
		telegramHTTPClient: &http.Client{Timeout: 15 * time.Second},
		pushAllowLocal:     os.Getenv("PUSH_ALLOW_LOCAL_ENDPOINTS") == "true",
	}
	if err := s.migrate(); err != nil {
		return nil, err
	}
	if s.demoMode {
		s.seedLegacyDemoUser()
	}
	if honorSeedEnv && os.Getenv("SEED_DEMO") == "true" {
		// Log and continue on seed failure: the seed is one transaction,
		// so a failure leaves no partial demo content, and demo content
		// must never take the real service down. The error is loud in the
		// logs; `server -seed` surfaces it as a non-zero exit instead.
		if result, err := s.seedDemoContent(); err != nil {
			log.Printf("SEED_DEMO: demo seed failed, continuing without it: %v", err)
		} else {
			log.Printf("SEED_DEMO: demo seed complete: %s", result)
		}
	}
	// Seed/demo users created above get referral codes now (migrate
	// already backfilled pre-existing users); then flush any push rows
	// queued before a restart.
	_ = s.backfillReferralCodes()
	go s.dispatchPushQueue()
	go s.dispatchTelegramQueue()
	go s.digestScheduler()
	if s.telegramToken != "" {
		go s.opsNotifyLoop()              // sev3 ops DM doorbell (opsevents.go)
		s.startTelegramMenuRegistration() // admin /ops menu, chat-scoped (telegram_menu.go)
	}
	s.startMoneyReconLoop() // hourly invariants + daily Paystack balance (money_recon.go)
	s.startStuckMoneyLoop() // hourly stuck-money + backup staleness (stuck_money.go)
	s.startFraudFlagsLoop() // hourly fraud-flag scan, flag-only (fraud_flags.go)
	return s, nil
}

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func (s *Server) addColumn(table, col, def string) {
	rows, err := s.db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull, pk int
		var dflt sql.NullString
		if rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk) == nil && name == col {
			return
		}
	}
	_, _ = s.db.Exec(`ALTER TABLE ` + table + ` ADD COLUMN ` + col + ` ` + def)
}

func (s *Server) migrate() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS users(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  email TEXT UNIQUE NOT NULL,
  name TEXT NOT NULL,
  password_hash TEXT NOT NULL,
  bio TEXT NOT NULL DEFAULT '',
  location TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS sessions(
  token TEXT PRIMARY KEY,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  expires_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS posts(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  author_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  body TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS likes(
  post_id INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  PRIMARY KEY(post_id, user_id)
);
CREATE TABLE IF NOT EXISTS comments(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  post_id INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
  author_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  body TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS messages(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  from_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  to_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  body TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS friendships(
  requester_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  addressee_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  status TEXT NOT NULL DEFAULT 'pending',
  PRIMARY KEY(requester_id, addressee_id)
);
CREATE TABLE IF NOT EXISTS groups(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  owner_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS group_members(
  group_id INTEGER NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  PRIMARY KEY(group_id, user_id)
);
CREATE TABLE IF NOT EXISTS notifications(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  actor_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind TEXT NOT NULL,
  text TEXT NOT NULL,
  ref_id INTEGER NOT NULL DEFAULT 0,
  is_read INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS saved_posts(
  post_id INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  PRIMARY KEY(post_id, user_id)
);
CREATE TABLE IF NOT EXISTS wall_comments(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  profile_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  author_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  body TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS stories(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  author_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  body TEXT NOT NULL DEFAULT '',
  image_url TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  expires_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS story_views(
  story_id INTEGER NOT NULL REFERENCES stories(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  viewed_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(story_id, user_id)
);
CREATE TABLE IF NOT EXISTS reactions(
  post_id INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind TEXT NOT NULL,
  PRIMARY KEY(post_id, user_id)
);
CREATE TABLE IF NOT EXISTS follows(
  follower_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  followee_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(follower_id, followee_id)
);
CREATE TABLE IF NOT EXISTS events(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  creator_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  title TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  location TEXT NOT NULL DEFAULT '',
  starts_at TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS event_rsvps(
  event_id INTEGER NOT NULL REFERENCES events(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  status TEXT NOT NULL,
  PRIMARY KEY(event_id, user_id)
);
CREATE TABLE IF NOT EXISTS listings(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  seller_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  title TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  price_naira INTEGER NOT NULL DEFAULT 0,
  category TEXT NOT NULL DEFAULT 'general',
  image_url TEXT NOT NULL DEFAULT '',
  sold INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE TABLE IF NOT EXISTS poll_options(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  post_id INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
  label TEXT NOT NULL,
  sort INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS poll_votes(
  post_id INTEGER NOT NULL REFERENCES posts(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  option_id INTEGER NOT NULL REFERENCES poll_options(id) ON DELETE CASCADE,
  PRIMARY KEY(post_id, user_id)
);
CREATE TABLE IF NOT EXISTS shouts(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  author_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  body TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now'))
);`)
	if err != nil {
		return err
	}
	s.addColumn("users", "status", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("users", "avatar_url", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("users", "last_seen", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("users", "is_admin", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("users", "is_banned", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("users", "is_test", "INTEGER NOT NULL DEFAULT 0")
	// Reserved example domains can never be real users: accounts created
	// for verification runs with them are test accounts and stay out of
	// public stats/showcases (see landing.go). Idempotent backfill.
	_, _ = s.db.Exec(`UPDATE users SET is_test=1 WHERE is_test=0 AND (
		lower(email) LIKE '%@example.com' OR lower(email) LIKE '%@example.org'
		OR lower(email) LIKE '%@example.net' OR lower(email) LIKE '%.example'
		OR lower(email) LIKE '%.invalid' OR lower(email) LIKE '%.test')`)
	s.addColumn("posts", "title", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("posts", "type", "TEXT NOT NULL DEFAULT 'post'")
	s.addColumn("posts", "image_url", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("posts", "group_id", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("users", "username", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("posts", "audience", "TEXT NOT NULL DEFAULT 'public'")
	s.addColumn("posts", "shared_post_id", "INTEGER NOT NULL DEFAULT 0")
	s.addColumn("posts", "edited_at", "TEXT NOT NULL DEFAULT ''")
	s.addColumn("comments", "parent_id", "INTEGER NOT NULL DEFAULT 0")
	_, _ = s.db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS idx_users_username ON users(username) WHERE username<>''`)
	s.backfillUsernames()
	if err := s.migrateAuth(); err != nil {
		return err
	}
	if err := s.migrateFreelance(); err != nil {
		return err
	}
	if err := s.migrateMarket(); err != nil {
		return err
	}
	// After migrateFreelance/migrateMarket: ledger + contracts tables exist.
	if err := s.migrateGrowth(); err != nil {
		return err
	}
	for _, m := range []func() error{s.migrateSecurity2, s.migrateDiscovery, s.migrateWork2, s.migrateSocial2, s.migrateGroups, s.migratePlatform, s.migrateTrust58, s.migrateOnboarding, s.migrateAdminOps, s.migrateEngage, s.migrateProfile, s.migrateStories, s.migrateVideo, s.migratePerf, s.migrateAbuse, s.migrateTxnRefs, s.migrateEscrowAdmin, s.migrateBadges, s.migrateMaster, s.migrateAutoFollow, s.migrateFun, s.migrateOAuth, s.migrateAuditFixes, s.migrateTelegram, s.migrateTelegram2, s.migrateTelegramChannel, s.migrateTelegramWelcome, s.migrateAffiliate, s.migratePasskeys, s.migrateExtras, s.migrateChatMedia, s.migrateAnalytics, s.migrateReferralPlan, s.migrateOpsEvents, s.migrateMoneyRecon, s.migrateFraudFlags, s.migrateSupport, s.migrateVerification} {
		if err := m(); err != nil {
			return err
		}
	}
	return s.migrateIndexes()
}

// seedLegacyDemoUser is the original DEMO_MODE behaviour: on a completely
// empty database, create one admin demo login. The richer, labelled demo
// catalogue lives in seed.go (SEED_DEMO / -seed) and does not use this.
func (s *Server) seedLegacyDemoUser() {
	var count int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&count)
	if count > 0 {
		return
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte("demo-password"), bcrypt.DefaultCost)
	res, err := s.db.Exec(`INSERT INTO users(email,name,password_hash,bio,location,status,is_admin,username) VALUES(?,?,?,?,?,?,1,'demo')`,
		"demo@mercureal.chat", "Demo User", string(hash), "Exploring KudiCircle.", "Kano, Nigeria", "Building in public")
	if err != nil {
		return
	}
	id, _ := res.LastInsertId()
	_, _ = s.db.Exec(`INSERT INTO posts(author_id,body) VALUES(?,?)`, id, "Welcome to KudiCircle — a modern social core built with Go and React.")
	_, _ = s.db.Exec(`INSERT INTO posts(author_id,body) VALUES(?,?)`, id, "Create an account, post to the feed, join a group, and message other members privately.")
	g, _ := s.db.Exec(`INSERT INTO groups(name,description,owner_id) VALUES(?,?,?)`, "MercuReal Builders", "A place to share what you are building.", id)
	gid, _ := g.LastInsertId()
	_, _ = s.db.Exec(`INSERT INTO group_members(group_id,user_id) VALUES(?,?)`, gid, id)
	_, _ = s.db.Exec(`INSERT INTO shouts(author_id,body) VALUES(?,?)`, id, "Welcome to the shoutbox — say hello!")
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, map[string]string{"status": "ok"}) })
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if err := s.db.Ping(); err != nil {
			writeJSON(w, 503, map[string]string{"status": "unavailable"})
			return
		}
		writeJSON(w, 200, map[string]string{"status": "ready"})
	})
	mux.HandleFunc("GET /api/public/landing", s.publicLanding)
	mux.HandleFunc("GET /api/public/jobs", s.publicJobs)
	mux.HandleFunc("POST /api/auth/captcha/email-code", s.captchaEmailCode)
	mux.HandleFunc("GET /api/auth/captcha", s.captchaHandler)
	mux.HandleFunc("GET /api/auth/username-available", s.usernameAvailable)
	mux.HandleFunc("POST /api/auth/signup", s.signup)
	mux.HandleFunc("POST /api/auth/login", s.login)
	mux.HandleFunc("POST /api/auth/logout", s.requireAuth(s.logout))
	mux.HandleFunc("POST /api/auth/forgot-password", s.forgotPassword)
	mux.HandleFunc("POST /api/auth/reset-password", s.resetPassword)
	mux.HandleFunc("POST /api/auth/verify-email", s.verifyEmail)
	mux.HandleFunc("POST /api/auth/resend-verification", s.requireAuth(s.resendVerification))
	mux.HandleFunc("GET /api/auth/sessions", s.requireAuth(s.listSessions))
	mux.HandleFunc("DELETE /api/auth/sessions/{id}", s.requireAuth(s.revokeSession))
	mux.HandleFunc("POST /api/auth/logout-all", s.requireAuth(s.logoutAll))
	mux.HandleFunc("GET /api/admin/password-resets", s.requireAuth(s.adminPasswordResets))
	mux.HandleFunc("POST /api/admin/backup/latest", s.requireAuth(s.adminLatestBackup))
	mux.HandleFunc("GET /api/me", s.meSession)
	mux.HandleFunc("PATCH /api/me", s.requireAuth(s.updateMe))
	mux.HandleFunc("POST /api/me/avatar", s.requireAuth(s.uploadAvatar))
	mux.HandleFunc("GET /api/posts", s.requireAuth(s.listPosts))
	mux.HandleFunc("POST /api/posts", s.requireAuth(s.createPost))
	mux.HandleFunc("DELETE /api/posts/{id}", s.requireAuth(s.deletePost))
	mux.HandleFunc("POST /api/posts/{id}/like", s.requireAuth(s.toggleLike))
	mux.HandleFunc("POST /api/posts/{id}/save", s.requireAuth(s.toggleSave))
	mux.HandleFunc("GET /api/saved", s.requireAuth(s.listSaved))
	mux.HandleFunc("GET /api/posts/{id}/comments", s.requireAuth(s.listComments))
	mux.HandleFunc("POST /api/posts/{id}/comments", s.requireAuth(s.createComment))
	mux.HandleFunc("GET /api/users", s.requireAuth(s.listUsers))
	mux.HandleFunc("GET /api/users/{id}", s.requireAuth(s.getUser))
	mux.HandleFunc("GET /api/users/{id}/posts", s.requireAuth(s.userPosts))
	mux.HandleFunc("POST /api/users/{id}/poke", s.requireAuth(s.poke))
	mux.HandleFunc("GET /api/users/{id}/wall", s.requireAuth(s.listWall))
	mux.HandleFunc("POST /api/users/{id}/wall", s.requireAuth(s.createWall))
	mux.HandleFunc("POST /api/friends/{id}", s.requireAuth(s.requestFriend))
	mux.HandleFunc("POST /api/friends/{id}/accept", s.requireAuth(s.acceptFriend))
	mux.HandleFunc("GET /api/messages/{userId}", s.requireAuth(s.listMessages))
	mux.HandleFunc("POST /api/messages/{userId}", s.requireAuth(s.sendMessage))
	mux.HandleFunc("GET /api/groups", s.requireAuth(s.listGroups))
	mux.HandleFunc("POST /api/groups", s.requireAuth(s.createGroup))
	mux.HandleFunc("GET /api/groups/{id}", s.requireAuth(s.getGroup))
	mux.HandleFunc("POST /api/groups/{id}/join", s.requireAuth(s.joinGroup))
	mux.HandleFunc("POST /api/groups/{id}/leave", s.requireAuth(s.leaveGroup))
	mux.HandleFunc("GET /api/groups/{id}/posts", s.requireAuth(s.groupPosts))
	mux.HandleFunc("GET /api/notifications", s.requireAuth(s.listNotifications))
	mux.HandleFunc("POST /api/notifications/read", s.requireAuth(s.readNotifications))
	mux.HandleFunc("GET /api/search", s.requireAuth(s.search))
	mux.HandleFunc("GET /api/shouts", s.requireAuth(s.listShouts))
	mux.HandleFunc("POST /api/shouts", s.requireAuth(s.createShout))
	mux.HandleFunc("POST /api/upload", s.requireAuth(s.uploadImage))
	mux.HandleFunc("POST /api/admin/users/{id}/ban", s.requireAuth(s.adminBan))
	mux.HandleFunc("GET /api/stories", s.requireAuth(s.listStories))
	mux.HandleFunc("POST /api/stories", s.requireAuth(s.createStory))
	mux.HandleFunc("POST /api/stories/{id}/view", s.requireAuth(s.viewStory))
	mux.HandleFunc("GET /api/stories/{id}/views", s.requireAuth(s.storyViews))
	mux.HandleFunc("DELETE /api/stories/{id}", s.requireAuth(s.deleteStory))
	mux.HandleFunc("PATCH /api/posts/{id}", s.requireAuth(s.editPost))
	mux.HandleFunc("POST /api/posts/{id}/react", s.requireAuth(s.reactPost))
	mux.HandleFunc("POST /api/posts/{id}/share", s.requireAuth(s.sharePost))
	mux.HandleFunc("POST /api/posts/{id}/poll/vote", s.requireAuth(s.votePoll))
	mux.HandleFunc("POST /api/users/{id}/follow", s.requireAuth(s.toggleFollow))
	mux.HandleFunc("GET /api/events", s.requireAuth(s.listEvents))
	mux.HandleFunc("POST /api/events", s.requireAuth(s.createEvent))
	mux.HandleFunc("POST /api/events/{id}/rsvp", s.requireAuth(s.rsvpEvent))
	mux.HandleFunc("DELETE /api/events/{id}", s.requireAuth(s.deleteEvent))
	mux.HandleFunc("GET /api/listings", s.requireAuth(s.listListings))
	mux.HandleFunc("POST /api/listings", s.requireAuth(s.createListing))
	mux.HandleFunc("PATCH /api/listings/{id}", s.requireAuth(s.updateListing))
	mux.HandleFunc("DELETE /api/listings/{id}", s.requireAuth(s.deleteListing))
	mux.HandleFunc("GET /api/memories", s.requireAuth(s.memories))
	s.registerFreelanceRoutes(mux)
	s.registerMarketRoutes(mux)
	s.registerGrowthRoutes(mux)
	s.registerSecurity2Routes(mux)
	s.registerDiscoveryRoutes(mux)
	s.registerWork2Routes(mux)
	s.registerSocial2Routes(mux)
	s.registerGroupAdminRoutes(mux) // scoped group admin rights (groups.go)
	s.registerPlatformRoutes(mux)
	s.registerEngageRoutes(mux)
	s.registerTrust58Routes(mux)
	s.registerOnboardingRoutes(mux) // + /share/... OG preview pages
	s.registerAdminOpsRoutes(mux)
	s.registerProfileRoutes(mux)
	s.registerStoryRoutes(mux)
	s.registerVideoRoutes(mux)
	s.registerAbuseRoutes(mux)           // admin abuse signals/blocklists (abuse.go)
	s.registerAuditLogRoutes(mux)        // admin audit log + session devices (auditlog.go)
	s.registerTxnRefRoutes(mux)          // txn references + invoice verify/QR (txnref.go)
	s.registerEscrowAdminRoutes(mux)     // admin escrow dashboard (escrow_admin.go)
	s.registerUserPickerRoutes(mux)      // search-as-you-type user picker (userpicker.go)
	s.registerBadgeRoutes(mux)           // badges + profile README (badges.go)
	s.registerMasterRoutes(mux)          // staff roles / master admin (master.go)
	s.registerAssistantRoutes(mux)       // AI help assistant (assistant.go)
	s.registerFunRoutes(mux)             // fun hub: streak/quiz/wheel/points (fun.go)
	s.registerOAuthRoutes(mux)           // social sign-in: Google/GitHub/Facebook/X (oauth.go)
	s.registerTelegramRoutes(mux)        // Telegram bot webhook + linking (telegram.go)
	s.registerAffiliateRoutes(mux)       // affiliate links + commission tracking (affiliate.go)
	s.registerPasskeyRoutes(mux)         // passkeys/WebAuthn (passkey.go)
	s.registerExtrasRoutes(mux)          // toolbox notes/tasks/links (extras.go)
	s.registerChatMediaRoutes(mux)       // DM media: photos/video/voice/files (chatmedia.go)
	s.registerAnalyticsRoutes(mux)       // admin analytics + page-visit beacon (analytics.go)
	s.registerReferralPlanRoutes(mux)    // full referral plan: credit/triggers (referral_plan.go)
	s.registerAutopilotGrowthRoutes(mux) // public SEO/digest/job alerts (autopilot_growth.go)
	s.registerAutopilotTrustRoutes(mux)  // dispute evidence/business verify/calls/errors (autopilot_trust.go)
	s.registerOpsRoutes(mux)             // ops wake-up queue ping-status (opsevents.go)
	s.registerMoneyReconRoutes(mux)      // money reconciliation guard (money_recon.go)
	s.registerStuckMoneyRoutes(mux)      // stuck-money watchdog (stuck_money.go)
	s.registerActivationRoutes(mux)      // activation segments, no sending (activation_segments.go)
	s.registerTrustBadgesRoutes(mux)     // trust signals (trust_badges.go)
	s.registerSitemapRoutes(mux)         // dynamic sitemap.xml (sitemap.go)
	s.registerTranslateRoutes(mux)       // content translation ha/yo/ig/pcm/en (translate.go)
	s.registerSupportRoutes(mux)         // support agent: tools+tickets (support_agent.go)
	s.registerVerificationRoutes(mux)    // tiered identity verification, provider-ready (verification.go)
	mux.HandleFunc("GET /uploads/", s.serveUpload)
	mux.Handle("/", s.static())
	return s.securityHeaders(s.apiGuard(mux))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func readJSON(r *http.Request, v any) error {
	raw, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, 1<<20))
	if err != nil {
		return err
	}
	// Captured for the idempotency fingerprint (audit_fixes.go);
	// credentials in the body are stripped before hashing.
	captureRequestBody(r, raw)
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func fail(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

type handlerFunc func(http.ResponseWriter, *http.Request, *User)

func (s *Server) requireAuth(next handlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, err := s.currentUser(r)
		if err != nil {
			fail(w, 401, "sign in required")
			return
		}
		if user.IsBanned {
			fail(w, 403, "this account is banned")
			return
		}
		if s.accountDeactivated(user.ID) {
			fail(w, 403, "this account is deactivated — sign in to reactivate it")
			return
		}
		if on, msg := s.maintenanceMode(); on && !user.IsAdmin && r.Method != http.MethodGet {
			if msg == "" {
				msg = "KudiCircle is briefly down for maintenance — please try again soon"
			}
			fail(w, 503, msg)
			return
		}
		_, _ = s.db.Exec(`UPDATE users SET last_seen=datetime('now') WHERE id=?`, user.ID)
		next(w, r, user)
	}
}

const userCols = `u.id,u.email,u.name,u.bio,u.location,u.status,u.avatar_url,u.is_admin,u.is_banned,u.username,u.email_verified,
 (u.last_seen <> '' AND u.last_seen > datetime('now','-5 minutes'))`

func scanUser(sc interface{ Scan(...any) error }) (User, error) {
	var u User
	var admin, banned, online, verified int
	err := sc.Scan(&u.ID, &u.Email, &u.Name, &u.Bio, &u.Location, &u.Status, &u.AvatarURL, &admin, &banned, &u.Username, &verified, &online)
	u.IsAdmin, u.IsBanned, u.Online, u.EmailVerified = admin == 1, banned == 1, online == 1, verified == 1
	return u, err
}

func (s *Server) notify(userID, actorID int64, kind, text string, refID int64) {
	if userID == actorID || userID == 0 {
		return
	}
	// Blocked pairs never notify each other (security kinds excepted).
	if actorID != 0 && notificationCategory(kind) != "security" && s.eitherBlocked(userID, actorID) {
		return
	}
	if !s.shouldNotify(userID, kind, "inapp", time.Now()) {
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO notifications(user_id,actor_id,kind,text,ref_id) VALUES(?,?,?,?,?)`,
		userID, actorID, kind, text, refID)
	if err != nil {
		return
	}
	notificationID, _ := res.LastInsertId()
	enqueuePushTx(tx, notificationID, userID, kind, text, refID)
	s.enqueueTelegramTx(tx, notificationID, userID, kind, text)
	if err := tx.Commit(); err != nil {
		return
	}
	go s.dispatchPushQueue()
	go s.dispatchTelegramQueue()
}

// meSession is the boot/session probe. Guests (no, expired or revoked
// session) get 200 {"user":null} instead of 401: the landing page calls
// this on every visit, and Search Console flagged the guest 401 as a
// page-resource error. Signed-in responses keep the exact user-object
// shape clients already consume; banned/deactivated keep their 403s.
// This is a probe only — every other /api/me* route still requireAuth.
func (s *Server) meSession(w http.ResponseWriter, r *http.Request) {
	user, err := s.currentUser(r)
	if err != nil {
		writeJSON(w, 200, map[string]any{"user": nil})
		return
	}
	if user.IsBanned {
		fail(w, 403, "this account is banned")
		return
	}
	if s.accountDeactivated(user.ID) {
		fail(w, 403, "this account is deactivated — sign in to reactivate it")
		return
	}
	_, _ = s.db.Exec(`UPDATE users SET last_seen=datetime('now') WHERE id=?`, user.ID)
	s.me(w, r, user)
}

func (s *Server) me(w http.ResponseWriter, r *http.Request, user *User) {
	user.StaffRole = s.staffRole(user)
	if staffLevel(user.StaffRole) >= staffLevel(staffRoleAdmin) {
		user.IsAdmin = true
	}
	s.enrichFollow(user, user)
	writeJSON(w, 200, user)
}

func (s *Server) updateMe(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct{ Name, Bio, Location, Status, Username string }
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.Name) == "" ||
		len(in.Name) > 80 || len(in.Bio) > 500 || len(in.Location) > 120 || len(in.Status) > 100 {
		fail(w, 400, "name is required; keep fields within limits")
		return
	}
	username := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(in.Username, "@")))
	if username == "" {
		username = user.Username
	}
	if !usernameRe.MatchString(username) {
		fail(w, 400, "username must be 3-30 lowercase letters, numbers, or underscores")
		return
	}
	if username != user.Username {
		// Rename: same reserved/brand/taken/similar guard as signup.
		// Keeping the current name skips it, so a legacy name can never
		// block an unrelated profile edit.
		if problem := s.usernameGuardProblem(username, user.ID); problem != "" {
			fail(w, 409, problem)
			return
		}
	}
	_, err := s.db.Exec(`UPDATE users SET name=?,bio=?,location=?,status=?,username=? WHERE id=?`,
		strings.TrimSpace(in.Name), strings.TrimSpace(in.Bio), strings.TrimSpace(in.Location), strings.TrimSpace(in.Status), username, user.ID)
	if err != nil {
		fail(w, 500, "could not update profile")
		return
	}
	user.Name, user.Bio, user.Location, user.Status, user.Username = strings.TrimSpace(in.Name), strings.TrimSpace(in.Bio), strings.TrimSpace(in.Location), strings.TrimSpace(in.Status), username
	writeJSON(w, 200, user)
}

// --- uploads ---

// saveUpload stores one public image upload: daily per-user quota
// (reserved before processing), server-side downscale/re-encode for
// JPEG/PNG (trust58.go), random name, exclusive create. kind is
// "image", "avatar" (capped smaller) or "cover" (profile banner).
func (s *Server) saveUpload(w http.ResponseWriter, r *http.Request, user *User, kind string) (string, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 6<<20)
	// Small in-memory threshold: larger parts spill to temp files instead
	// of RAM (the 6MB MaxBytesReader above still caps the total body).
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		fail(w, 400, "image must be 5MB or smaller")
		return "", false
	}
	defer r.MultipartForm.RemoveAll()
	file, header, err := r.FormFile("image")
	if err != nil {
		fail(w, 400, "no image provided")
		return "", false
	}
	defer file.Close()
	if header.Size > maxUploadBytes {
		fail(w, 400, "image must be 5MB or smaller")
		return "", false
	}
	data, err := io.ReadAll(io.LimitReader(file, maxUploadBytes+1))
	if err != nil || len(data) > maxUploadBytes {
		fail(w, 400, "image must be 5MB or smaller")
		return "", false
	}
	quotaID, problem := s.reserveUploadQuota(user.ID, kind, int64(len(data)))
	if problem != "" {
		fail(w, 429, problem)
		return "", false
	}
	maxDim, quality := 1600, 82
	if kind == "avatar" {
		maxDim, quality = 512, 85
	}
	if kind == "cover" {
		maxDim, quality = 1600, 82
	}
	img, problem := processImage(data, maxDim, quality)
	if problem != "" {
		s.releaseUploadQuota(quotaID)
		fail(w, 400, problem)
		return "", false
	}
	if s.imageBlocked(data, img.data) {
		s.releaseUploadQuota(quotaID)
		s.recordAbuseEvent(r, user.ID, "image_blocklisted", "upload matched the image hash blocklist")
		fail(w, 400, "that image can't be uploaded")
		return "", false
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		s.releaseUploadQuota(quotaID)
		fail(w, 500, "upload failed")
		return "", false
	}
	name := hex.EncodeToString(raw) + img.ext
	out, err := os.OpenFile(filepath.Join(s.dataDir, "uploads", name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		s.releaseUploadQuota(quotaID)
		fail(w, 500, "upload failed")
		return "", false
	}
	_, werr := out.Write(img.data)
	cerr := out.Close()
	if werr != nil || cerr != nil {
		_ = os.Remove(filepath.Join(s.dataDir, "uploads", name))
		s.releaseUploadQuota(quotaID)
		fail(w, 500, "upload failed")
		return "", false
	}
	s.finishUploadQuota(quotaID, name, img)
	return "/uploads/" + name, true
}

func (s *Server) uploadImage(w http.ResponseWriter, r *http.Request, user *User) {
	if url, ok := s.saveUpload(w, r, user, "image"); ok {
		writeJSON(w, 201, map[string]any{"url": url, "quota": s.uploadQuotaView(user.ID)})
	}
}

func (s *Server) uploadAvatar(w http.ResponseWriter, r *http.Request, user *User) {
	url, ok := s.saveUpload(w, r, user, "avatar")
	if !ok {
		return
	}
	_, _ = s.db.Exec(`UPDATE users SET avatar_url=? WHERE id=?`, url, user.ID)
	user.AvatarURL = url
	writeJSON(w, 200, user)
}

// --- posts ---

const postSelect = `
SELECT p.id,p.author_id,u.name,u.avatar_url,u.status,p.title,p.body,p.type,p.image_url,p.video_url,p.video_poster_url,p.group_id,
 COALESCE(g.name,''),p.created_at,
 (SELECT COUNT(*) FROM likes l WHERE l.post_id=p.id),
 EXISTS(SELECT 1 FROM likes l WHERE l.post_id=p.id AND l.user_id=?),
 EXISTS(SELECT 1 FROM saved_posts sp WHERE sp.post_id=p.id AND sp.user_id=?),
 (SELECT COUNT(*) FROM comments c WHERE c.post_id=p.id),
 u.username,p.audience,p.edited_at,p.shared_post_id,
 (SELECT COUNT(*) FROM posts sh WHERE sh.shared_post_id=p.id)
FROM posts p JOIN users u ON u.id=p.author_id LEFT JOIN groups g ON g.id=p.group_id `

func scanPost(rows interface{ Scan(...any) error }) (Post, error) {
	var p Post
	var liked, saved int
	err := rows.Scan(&p.ID, &p.AuthorID, &p.Author, &p.AuthorAvatar, &p.AuthorStatus, &p.Title, &p.Body,
		&p.Type, &p.ImageURL, &p.VideoURL, &p.VideoPosterURL, &p.GroupID, &p.GroupName, &p.CreatedAt, &p.Likes, &liked, &saved, &p.Comments,
		&p.AuthorUsername, &p.Audience, &p.EditedAt, &p.SharedPostID, &p.Shares)
	p.Liked, p.Saved = liked == 1, saved == 1
	return p, err
}

func (s *Server) fetchPosts(user *User, where string, args ...any) ([]Post, error) {
	posts, err := s.fetchPostsRaw(user, where, args...)
	if err != nil {
		return nil, err
	}
	s.enrichPosts(posts, user)
	return posts, nil
}

// fetchPostsRaw is fetchPosts without enrichment (perf.go's batched
// enrichment uses it for shared originals to avoid recursion).
func (s *Server) fetchPostsRaw(user *User, where string, args ...any) ([]Post, error) {
	full := append([]any{user.ID, user.ID}, args...)
	// Moderation-hidden posts never leave through a post read, whatever
	// WHERE fragment the caller built (feed, profile, group, search,
	// saved, memories, pinned, shared original, ...).
	rows, err := s.db.Query(postSelect+where+` AND p.moderation_hidden=0 ORDER BY p.id DESC LIMIT 100`, full...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	posts := []Post{}
	for rows.Next() {
		if p, err := scanPost(rows); err == nil {
			posts = append(posts, p)
		}
	}
	return posts, nil
}

func (s *Server) queryPosts(w http.ResponseWriter, user *User, where string, args ...any) {
	posts, err := s.fetchPosts(user, where, args...)
	if err != nil {
		fail(w, 500, "could not load posts")
		return
	}
	writeJSON(w, 200, posts)
}

func (s *Server) listPosts(w http.ResponseWriter, r *http.Request, user *User) {
	since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
	// Per-user 5s server-side cache; muted authors are filtered out of
	// the feed inside serveFeed (perf.go).
	s.serveFeed(w, r, user, since)
}

func (s *Server) userPosts(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	s.queryPosts(w, user, `WHERE p.author_id=? AND `+visibleClause, append([]any{id}, visibleArgs(user.ID)...)...)
}

func (s *Server) groupPosts(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	s.queryPosts(w, user, `WHERE p.group_id=? AND `+visibleClause, append([]any{id}, visibleArgs(user.ID)...)...)
}

func (s *Server) listSaved(w http.ResponseWriter, r *http.Request, user *User) {
	s.queryPosts(w, user, `WHERE EXISTS(SELECT 1 FROM saved_posts sp WHERE sp.post_id=p.id AND sp.user_id=?) AND `+visibleClause, append([]any{user.ID}, visibleArgs(user.ID)...)...)
}

func (s *Server) createPost(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Body           string   `json:"body"`
		Title          string   `json:"title"`
		Type           string   `json:"type"`
		ImageURL       string   `json:"imageUrl"`
		VideoURL       string   `json:"videoUrl"`
		VideoPosterURL string   `json:"videoPosterUrl"`
		GroupID        int64    `json:"groupId"`
		Audience       string   `json:"audience"`
		PollOptions    []string `json:"pollOptions"`
	}
	if err := readJSON(r, &in); err != nil {
		fail(w, 400, "invalid request")
		return
	}
	in.Body, in.Title = strings.TrimSpace(in.Body), strings.TrimSpace(in.Title)
	if in.Type != "note" {
		in.Type = "post"
	}
	limit := 2000
	if in.Type == "note" {
		limit = 10000
		if in.Title == "" || len(in.Title) > 200 {
			fail(w, 400, "notes need a title of 200 characters or fewer")
			return
		}
	}
	if (in.Body == "" && in.ImageURL == "" && in.VideoURL == "") || len(in.Body) > limit {
		fail(w, 400, "post body is empty or too long")
		return
	}
	if in.ImageURL != "" && !strings.HasPrefix(in.ImageURL, "/uploads/") {
		fail(w, 400, "invalid image")
		return
	}
	if !validVideoURL(in.VideoURL) || !validPosterURL(in.VideoPosterURL) {
		fail(w, 400, "invalid video")
		return
	}
	if in.Audience == "" {
		in.Audience = "public"
	}
	if !validAudience(in.Audience) {
		fail(w, 400, "audience must be public, friends, or only_me")
		return
	}
	pollOptions := []string{}
	for _, opt := range in.PollOptions {
		if opt = strings.TrimSpace(opt); opt != "" {
			if len(opt) > 80 {
				fail(w, 400, "poll options must be 80 characters or fewer")
				return
			}
			pollOptions = append(pollOptions, opt)
		}
	}
	if len(pollOptions) == 1 || len(pollOptions) > 6 {
		fail(w, 400, "a poll needs 2-6 options")
		return
	}
	if in.GroupID != 0 {
		var member int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM group_members WHERE group_id=? AND user_id=?`, in.GroupID, user.ID).Scan(&member)
		if member == 0 {
			fail(w, 403, "join the group before posting")
			return
		}
	}
	if !s.checkContentGuards(w, r, user, "post", in.Title+" "+in.Body) {
		return
	}
	res, err := s.db.Exec(`INSERT INTO posts(author_id,body,title,type,image_url,video_url,video_poster_url,group_id,audience) VALUES(?,?,?,?,?,?,?,?,?)`,
		user.ID, in.Body, in.Title, in.Type, in.ImageURL, in.VideoURL, in.VideoPosterURL, in.GroupID, in.Audience)
	if err != nil {
		fail(w, 500, "could not post")
		return
	}
	id, _ := res.LastInsertId()
	for i, opt := range pollOptions {
		_, _ = s.db.Exec(`INSERT INTO poll_options(post_id,label,sort) VALUES(?,?,?)`, id, opt, i)
	}
	s.notifyMentions(user, in.Body, id)
	writeJSON(w, 201, map[string]int64{"id": id})
}

func (s *Server) deletePost(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	q := `DELETE FROM posts WHERE id=? AND author_id=?`
	args := []any{id, user.ID}
	if user.IsAdmin {
		q, args = `DELETE FROM posts WHERE id=?`, []any{id}
	}
	res, err := s.db.Exec(q, args...)
	if err != nil {
		fail(w, 500, "could not delete post")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "post not found")
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) postAuthor(id int64) int64 {
	var author int64
	_ = s.db.QueryRow(`SELECT author_id FROM posts WHERE id=?`, id).Scan(&author)
	return author
}

func (s *Server) toggleLike(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if _, _, ok := s.canViewPost(user, id); !ok {
		fail(w, 404, "post not found")
		return
	}
	res, _ := s.db.Exec(`DELETE FROM likes WHERE post_id=? AND user_id=?`, id, user.ID)
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := s.db.Exec(`INSERT INTO likes(post_id,user_id) VALUES(?,?)`, id, user.ID); err != nil {
			fail(w, 404, "post not found")
			return
		}
		_, _ = s.db.Exec(`INSERT INTO reactions(post_id,user_id,kind) VALUES(?,?,'like')
			ON CONFLICT(post_id,user_id) DO NOTHING`, id, user.ID)
		s.notify(s.postAuthor(id), user.ID, "like", user.Name+" liked your post", id)
	} else {
		_, _ = s.db.Exec(`DELETE FROM reactions WHERE post_id=? AND user_id=? AND kind='like'`, id, user.ID)
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) toggleSave(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if _, _, ok := s.canViewPost(user, id); !ok {
		fail(w, 404, "post not found")
		return
	}
	res, _ := s.db.Exec(`DELETE FROM saved_posts WHERE post_id=? AND user_id=?`, id, user.ID)
	if n, _ := res.RowsAffected(); n == 0 {
		if _, err := s.db.Exec(`INSERT INTO saved_posts(post_id,user_id) VALUES(?,?)`, id, user.ID); err != nil {
			fail(w, 404, "post not found")
			return
		}
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) listComments(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if _, _, ok := s.canViewPost(user, id); !ok {
		fail(w, 404, "post not found")
		return
	}
	rows, err := s.db.Query(`SELECT c.id,c.author_id,u.name,u.avatar_url,u.username,c.parent_id,c.body,c.created_at FROM comments c JOIN users u ON u.id=c.author_id WHERE c.post_id=? AND c.moderation_hidden=0 ORDER BY c.id`, id)
	if err != nil {
		fail(w, 500, "could not load comments")
		return
	}
	defer rows.Close()
	comments := []Comment{}
	for rows.Next() {
		var c Comment
		if err := rows.Scan(&c.ID, &c.AuthorID, &c.Author, &c.AuthorAvatar, &c.Username, &c.ParentID, &c.Body, &c.CreatedAt); err == nil {
			comments = append(comments, c)
		}
	}
	writeJSON(w, 200, comments)
}

func (s *Server) createComment(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var in struct {
		Body     string `json:"body"`
		ParentID int64  `json:"parentId"`
	}
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.Body) == "" || len(in.Body) > 1000 {
		fail(w, 400, "comment must be 1-1000 characters")
		return
	}
	postAuthor, _, ok := s.canViewPost(user, id)
	if !ok {
		fail(w, 404, "post not found")
		return
	}
	// Group posts: only members may comment (matrix: member = post/comment).
	var postGroupID int64
	_ = s.db.QueryRow(`SELECT group_id FROM posts WHERE id=?`, id).Scan(&postGroupID)
	if postGroupID != 0 && !user.IsAdmin && s.s2GroupRole(postGroupID, user.ID) == "" {
		fail(w, 403, "join the group before commenting")
		return
	}
	if s.eitherBlocked(user.ID, postAuthor) {
		fail(w, 403, "you cannot comment on this post")
		return
	}
	parentID := int64(0)
	var parentAuthor int64
	if in.ParentID != 0 {
		var grandparent int64
		if err := s.db.QueryRow(`SELECT author_id,parent_id FROM comments WHERE id=? AND post_id=?`, in.ParentID, id).
			Scan(&parentAuthor, &grandparent); err != nil {
			fail(w, 400, "parent comment not found on this post")
			return
		}
		if s.eitherBlocked(user.ID, parentAuthor) {
			fail(w, 403, "you cannot reply to this comment")
			return
		}
		parentID = in.ParentID
		if grandparent != 0 {
			parentID = grandparent // one nesting level: replies attach to the root
		}
	}
	if !s.checkContentGuards(w, r, user, "comment", in.Body) {
		return
	}
	res, err := s.db.Exec(`INSERT INTO comments(post_id,author_id,body,parent_id) VALUES(?,?,?,?)`, id, user.ID, strings.TrimSpace(in.Body), parentID)
	if err != nil {
		fail(w, 404, "post not found")
		return
	}
	commentID, _ := res.LastInsertId()
	if parentAuthor != 0 {
		s.notify(parentAuthor, user.ID, "comment_reply", user.Name+" replied to your comment", id)
	}
	s.notify(s.postAuthor(id), user.ID, "comment", user.Name+" commented on your post", id)
	s.notifyMentions(user, in.Body, commentID)
	writeJSON(w, 201, map[string]bool{"ok": true})
}

// --- people / profiles ---

func (s *Server) friendStatus(me, other int64) string {
	if me == other {
		return "self"
	}
	var status string
	var requester int64
	err := s.db.QueryRow(`SELECT requester_id,status FROM friendships
WHERE (requester_id=? AND addressee_id=?) OR (requester_id=? AND addressee_id=?)`,
		me, other, other, me).Scan(&requester, &status)
	if err != nil {
		return "none"
	}
	if status == "accepted" {
		return "accepted"
	}
	if requester == me {
		return "pending_out"
	}
	return "pending_in"
}

// peopleListUser is one Find People card: the base user fields (never
// email) plus the profile headline and demo-account flag.
type peopleListUser struct {
	User
	Headline string `json:"headline"`
	IsDemo   bool   `json:"isDemo"`
}

// listUsers backs Find People. Excluded: self, banned, deactivated,
// blocked in either direction, and non-discoverable
// (privacy_discoverable=0) or private-visibility accounts — except that
// an accepted friend still sees those last two (they already know each
// other; friend/follow state is included so the card can show it).
func (s *Server) listUsers(w http.ResponseWriter, r *http.Request, user *User) {
	rows, err := s.db.Query(`SELECT `+userCols+`,u.headline,u.profile_privacy_json,
		(lower(u.email) LIKE '%@demo.kudicircle.local' OR lower(u.username) LIKE 'demo\_%' ESCAPE '\')
		FROM users u
		WHERE u.id<>? AND u.is_banned=0 AND u.deactivated_at=''
		AND NOT EXISTS(SELECT 1 FROM user_blocks b
			WHERE (b.blocker_id=? AND b.blocked_id=u.id) OR (b.blocker_id=u.id AND b.blocked_id=?))
		AND ((u.privacy_discoverable=1 AND u.privacy_visibility<>'private')
			OR EXISTS(SELECT 1 FROM friendships f WHERE f.status='accepted'
				AND ((f.requester_id=? AND f.addressee_id=u.id) OR (f.requester_id=u.id AND f.addressee_id=?))))
		ORDER BY u.name LIMIT 100`,
		user.ID, user.ID, user.ID, user.ID, user.ID)
	if err != nil {
		fail(w, 500, "could not load people")
		return
	}
	defer rows.Close()
	users := []peopleListUser{}
	privacyByID := map[int64]string{}
	for rows.Next() {
		var entry peopleListUser
		var admin, banned, online, verified, isDemo int
		var privacyJSON string
		u := &entry.User
		if err := rows.Scan(&u.ID, &u.Email, &u.Name, &u.Bio, &u.Location, &u.Status, &u.AvatarURL,
			&admin, &banned, &u.Username, &verified, &online,
			&entry.Headline, &privacyJSON, &isDemo); err != nil {
			continue
		}
		u.Email = "" // never leak another user's email (isDemo carries the demo signal)
		u.IsAdmin, u.IsBanned, u.Online, u.EmailVerified = admin == 1, banned == 1, online == 1, verified == 1
		entry.IsDemo = isDemo == 1
		privacyByID[u.ID] = privacyJSON
		users = append(users, entry)
	}
	rows.Close()
	// Friend status + follow counts for the whole page in 4 queries
	// (was 4 per row); see perf.go.
	s.batchFriendAndFollow(users, user)
	for i := range users {
		// Respect per-section profile privacy for the about fields on
		// the card, same as the rich profile endpoint.
		if !canSeeProfileSection(false, users[i].Friend, parseProfilePrivacy(privacyByID[users[i].ID])["about"]) {
			users[i].Bio, users[i].Location, users[i].Status, users[i].Headline = "", "", "", ""
		}
	}
	writeJSON(w, 200, users)
}

func (s *Server) getUser(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	u, err := scanUser(s.db.QueryRow(`SELECT `+userCols+` FROM users u WHERE u.id=?`, id))
	if err != nil {
		fail(w, 404, "user not found")
		return
	}
	if u.ID != user.ID {
		u.Email = ""
		// Legacy endpoint must not bypass profile privacy (audit
		// 2026-12-16): banned/deactivated accounts 404 for non-admins,
		// blocked/private/friends-only viewers get identity header only.
		var banned int
		var deactivatedAt, visibility, privacyJSON string
		_ = s.db.QueryRow(`SELECT is_banned,deactivated_at,privacy_visibility,profile_privacy_json FROM users WHERE id=?`, u.ID).
			Scan(&banned, &deactivatedAt, &visibility, &privacyJSON)
		if (banned == 1 || deactivatedAt != "") && !user.IsAdmin {
			fail(w, 404, "user not found")
			return
		}
		friend := s.friendStatus(user.ID, u.ID)
		if s.eitherBlocked(user.ID, u.ID) || (visibility != "public" && friend != "accepted") ||
			!canSeeProfileSection(false, friend, parseProfilePrivacy(privacyJSON)["about"]) {
			u.Bio, u.Location, u.Status = "", "", ""
		}
	}
	u.Friend = s.friendStatus(user.ID, u.ID)
	s.enrichFollow(&u, user)
	writeJSON(w, 200, u)
}

func (s *Server) poke(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if id == user.ID {
		fail(w, 400, "you cannot poke yourself")
		return
	}
	var exists int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE id=?`, id).Scan(&exists)
	if exists == 0 {
		fail(w, 404, "user not found")
		return
	}
	if s.eitherBlocked(user.ID, id) {
		fail(w, 403, "you cannot poke this user")
		return
	}
	s.notify(id, user.ID, "poke", user.Name+" poked you", user.ID)
	writeJSON(w, 201, map[string]bool{"ok": true})
}

func (s *Server) listWall(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if !s.checkWallAccess(w, user, id) {
		return
	}
	rows, err := s.db.Query(`SELECT c.id,c.author_id,u.name,c.body,c.created_at FROM wall_comments c
JOIN users u ON u.id=c.author_id WHERE c.profile_id=? AND c.moderation_hidden=0 ORDER BY c.id DESC LIMIT 100`, id)
	if err != nil {
		fail(w, 500, "could not load wall")
		return
	}
	defer rows.Close()
	out := []Comment{}
	for rows.Next() {
		var c Comment
		if err := rows.Scan(&c.ID, &c.AuthorID, &c.Author, &c.Body, &c.CreatedAt); err == nil {
			out = append(out, c)
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) createWall(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if !s.checkWallAccess(w, user, id) {
		return
	}
	var in struct{ Body string }
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.Body) == "" || len(in.Body) > 1000 {
		fail(w, 400, "wall comment must be 1-1000 characters")
		return
	}
	if !s.checkContentGuards(w, r, user, "wall", in.Body) {
		return
	}
	if _, err := s.db.Exec(`INSERT INTO wall_comments(profile_id,author_id,body) VALUES(?,?,?)`, id, user.ID, strings.TrimSpace(in.Body)); err != nil {
		fail(w, 404, "user not found")
		return
	}
	s.notify(id, user.ID, "wall", user.Name+" wrote on your wall", id)
	writeJSON(w, 201, map[string]bool{"ok": true})
}

func (s *Server) requestFriend(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if id == user.ID {
		fail(w, 400, "you cannot friend yourself")
		return
	}
	if s.eitherBlocked(user.ID, id) {
		fail(w, 403, "you cannot send this user a friend request")
		return
	}
	if s.friendStatus(user.ID, id) != "none" {
		writeJSON(w, 200, map[string]bool{"ok": true})
		return
	}
	if _, err := s.db.Exec(`INSERT INTO friendships(requester_id,addressee_id) VALUES(?,?)`, user.ID, id); err != nil {
		fail(w, 404, "user not found")
		return
	}
	s.notify(id, user.ID, "friend_request", user.Name+" sent you a friend request", user.ID)
	writeJSON(w, 201, map[string]bool{"ok": true})
}

func (s *Server) acceptFriend(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	res, err := s.db.Exec(`UPDATE friendships SET status='accepted' WHERE requester_id=? AND addressee_id=?`, id, user.ID)
	if err != nil {
		fail(w, 500, "could not accept request")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "request not found")
		return
	}
	s.notify(id, user.ID, "friend_accept", user.Name+" accepted your friend request", user.ID)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- messages ---

func (s *Server) listMessages(w http.ResponseWriter, r *http.Request, user *User) {
	other, _ := strconv.ParseInt(r.PathValue("userId"), 10, 64)
	rows, err := s.db.Query(`SELECT id,from_id,to_id,body,created_at FROM messages
WHERE ((from_id=? AND to_id=?) OR (from_id=? AND to_id=?)) AND moderation_hidden=0
ORDER BY id DESC LIMIT 200`, user.ID, other, other, user.ID)
	if err != nil {
		fail(w, 500, "could not load messages")
		return
	}
	defer rows.Close()
	messages := []Message{}
	for rows.Next() {
		var m Message
		if err := rows.Scan(&m.ID, &m.FromID, &m.ToID, &m.Body, &m.CreatedAt); err == nil {
			messages = append(messages, m)
		}
	}
	for i, j := 0, len(messages)-1; i < j; i, j = i+1, j-1 {
		messages[i], messages[j] = messages[j], messages[i]
	}
	writeJSON(w, 200, messages)
}

// canMessage reports whether sender may DM recipient, and why not.
// Friends-only for new conversations (Lee's rule): accepted friends may
// message; an existing thread or a contract relationship (client <-->
// freelancer) may continue so work chats are not cut off. Blocks always
// win, and a recipient whose message policy is "none" receives no DMs.
func (s *Server) canMessage(senderID, recipientID int64) (bool, string) {
	if recipientID <= 0 || senderID == recipientID {
		return false, "you cannot message this user"
	}
	var banned int
	var deactivated string
	if err := s.db.QueryRow(`SELECT is_banned,deactivated_at FROM users WHERE id=?`, recipientID).
		Scan(&banned, &deactivated); err != nil {
		return false, "user not found"
	}
	if banned == 1 || deactivated != "" {
		return false, "you cannot message this user"
	}
	if s.eitherBlocked(senderID, recipientID) {
		return false, "you cannot message this user"
	}
	if s.privacyOf(recipientID).MessagePolicy == "none" {
		return false, "this person is not accepting messages"
	}
	if s.friendStatus(senderID, recipientID) == "accepted" {
		return true, ""
	}
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM messages
		WHERE (from_id=? AND to_id=?) OR (from_id=? AND to_id=?)`,
		senderID, recipientID, recipientID, senderID).Scan(&n)
	if n > 0 {
		return true, "" // existing conversation continues
	}
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM contracts
		WHERE (client_id=? AND freelancer_id=?) OR (client_id=? AND freelancer_id=?)`,
		senderID, recipientID, recipientID, senderID).Scan(&n)
	if n > 0 {
		return true, "" // contract parties can always coordinate work
	}
	return false, "you can only message friends — send a friend request first"
}

func (s *Server) sendMessage(w http.ResponseWriter, r *http.Request, user *User) {
	other, _ := strconv.ParseInt(r.PathValue("userId"), 10, 64)
	var in struct{ Body string }
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.Body) == "" || len(in.Body) > 2000 {
		fail(w, 400, "message must be 1-2000 characters")
		return
	}
	if ok, why := s.canMessage(user.ID, other); !ok {
		fail(w, 403, why)
		return
	}
	if !s.checkContentGuards(w, r, user, "message", in.Body) {
		return
	}
	if _, err := s.db.Exec(`INSERT INTO messages(from_id,to_id,body) VALUES(?,?,?)`, user.ID, other, strings.TrimSpace(in.Body)); err != nil {
		fail(w, 404, "user not found")
		return
	}
	s.notify(other, user.ID, "message", user.Name+" sent you a message", user.ID)
	writeJSON(w, 201, map[string]bool{"ok": true})
}

// --- groups ---

// groupSelect takes the viewer id five times (groupSelectArgs): joined,
// join-pending, then the myRole CASE. Callers append any WHERE args after.
const groupSelect = `
SELECT g.id,g.name,g.description,g.owner_id,u.name,
 (SELECT COUNT(*) FROM group_members m WHERE m.group_id=g.id),
 EXISTS(SELECT 1 FROM group_members m WHERE m.group_id=g.id AND m.user_id=?),
 g.created_at,
 g.join_approval,
 EXISTS(SELECT 1 FROM group_join_requests req WHERE req.group_id=g.id AND req.user_id=?),
 CASE WHEN g.owner_id=? THEN 'owner'
      WHEN EXISTS(SELECT 1 FROM group_members m WHERE m.group_id=g.id AND m.user_id=?)
      THEN COALESCE((SELECT role FROM s2_group_roles gr
                     WHERE gr.group_id=g.id AND gr.user_id=?),'member')
      ELSE '' END
FROM groups g JOIN users u ON u.id=g.owner_id `

func groupSelectArgs(viewerID int64) []any {
	return []any{viewerID, viewerID, viewerID, viewerID, viewerID}
}

func scanGroup(sc interface{ Scan(...any) error }) (Group, error) {
	var g Group
	var joined, joinApproval, joinPending int
	err := sc.Scan(&g.ID, &g.Name, &g.Description, &g.OwnerID, &g.Owner, &g.Members, &joined, &g.CreatedAt, &joinApproval, &joinPending, &g.MyRole)
	g.Joined = joined == 1
	g.JoinApproval = joinApproval == 1
	g.JoinPending = joinPending == 1
	return g, err
}

func (s *Server) listGroups(w http.ResponseWriter, r *http.Request, user *User) {
	rows, err := s.db.Query(groupSelect+`ORDER BY g.id DESC LIMIT 100`, groupSelectArgs(user.ID)...)
	if err != nil {
		fail(w, 500, "could not load groups")
		return
	}
	defer rows.Close()
	groups := []Group{}
	for rows.Next() {
		if g, err := scanGroup(rows); err == nil {
			groups = append(groups, g)
		}
	}
	writeJSON(w, 200, groups)
}

func (s *Server) createGroup(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct {
		Name         string `json:"name"`
		Description  string `json:"description"`
		JoinApproval bool   `json:"joinApproval"`
	}
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.Name) == "" || len(in.Name) > 100 || len(in.Description) > 500 {
		fail(w, 400, "group name is required (max 100 chars)")
		return
	}
	res, err := s.db.Exec(`INSERT INTO groups(name,description,owner_id,join_approval) VALUES(?,?,?,?)`,
		strings.TrimSpace(in.Name), strings.TrimSpace(in.Description), user.ID, boolInt(in.JoinApproval))
	if err != nil {
		fail(w, 500, "could not create group")
		return
	}
	id, _ := res.LastInsertId()
	_, _ = s.db.Exec(`INSERT INTO group_members(group_id,user_id) VALUES(?,?)`, id, user.ID)
	writeJSON(w, 201, map[string]int64{"id": id})
}

func (s *Server) getGroup(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	g, err := scanGroup(s.db.QueryRow(groupSelect+`WHERE g.id=?`, append(groupSelectArgs(user.ID), id)...))
	if err != nil {
		fail(w, 404, "group not found")
		return
	}
	writeJSON(w, 200, g)
}

func (s *Server) joinGroup(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var owner int64
	var name string
	var joinApproval int
	if err := s.db.QueryRow(`SELECT owner_id,name,join_approval FROM groups WHERE id=?`, id).
		Scan(&owner, &name, &joinApproval); err != nil {
		fail(w, 404, "group not found")
		return
	}
	if s.s2GroupRole(id, user.ID) != "" {
		writeJSON(w, 200, map[string]any{"ok": true, "status": "joined", "joined": true})
		return
	}
	if joinApproval == 1 {
		// Approval group: joining only files a pending request; a
		// moderator+ approves or denies it (groups.go).
		if _, err := s.db.Exec(`INSERT OR IGNORE INTO group_join_requests(group_id,user_id) VALUES(?,?)`,
			id, user.ID); err != nil {
			fail(w, 500, "could not request to join")
			return
		}
		s.notifyGroupModerators(id, user.ID, "group_join_request",
			user.Name+" requested to join "+name)
		writeJSON(w, 200, map[string]any{"ok": true, "status": "pending", "joined": false, "joinPending": true})
		return
	}
	if _, err := s.db.Exec(`INSERT OR IGNORE INTO group_members(group_id,user_id) VALUES(?,?)`, id, user.ID); err != nil {
		fail(w, 500, "could not join group")
		return
	}
	_, _ = s.db.Exec(`DELETE FROM group_join_requests WHERE group_id=? AND user_id=?`, id, user.ID)
	if owner != user.ID {
		s.notify(owner, user.ID, "group_join", user.Name+" joined your group "+name, id)
	}
	writeJSON(w, 200, map[string]any{"ok": true, "status": "joined", "joined": true})
}

func (s *Server) leaveGroup(w http.ResponseWriter, r *http.Request, user *User) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	var owner int64
	if err := s.db.QueryRow(`SELECT owner_id FROM groups WHERE id=?`, id).Scan(&owner); err != nil {
		fail(w, 404, "group not found")
		return
	}
	if owner == user.ID {
		// The owner leaving would orphan the group; deleting it (or
		// keeping it) is the owner's explicit choice.
		fail(w, 400, "the group owner cannot leave; delete the group instead")
		return
	}
	_, _ = s.db.Exec(`DELETE FROM group_members WHERE group_id=? AND user_id=?`, id, user.ID)
	// A granted admin/moderator role does not survive leaving: rejoining
	// later must start as a plain member, not restore old privileges.
	_, _ = s.db.Exec(`DELETE FROM s2_group_roles WHERE group_id=? AND user_id=?`, id, user.ID)
	// Leaving also cancels any pending join request.
	_, _ = s.db.Exec(`DELETE FROM group_join_requests WHERE group_id=? AND user_id=?`, id, user.ID)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// --- notifications / search / shoutbox / admin ---

func (s *Server) listNotifications(w http.ResponseWriter, r *http.Request, user *User) {
	rows, err := s.db.Query(`SELECT n.id,n.kind,n.text,n.actor_id,u.name,n.ref_id,n.is_read,n.created_at
FROM notifications n JOIN users u ON u.id=n.actor_id WHERE n.user_id=? ORDER BY n.id DESC LIMIT 100`, user.ID)
	if err != nil {
		fail(w, 500, "could not load notifications")
		return
	}
	defer rows.Close()
	out := []Notification{}
	unread := 0
	for rows.Next() {
		var n Notification
		var read int
		if err := rows.Scan(&n.ID, &n.Kind, &n.Text, &n.ActorID, &n.Actor, &n.RefID, &read, &n.CreatedAt); err == nil {
			n.Read = read == 1
			if !n.Read {
				unread++
			}
			out = append(out, n)
		}
	}
	writeJSON(w, 200, map[string]any{"notifications": out, "unread": unread})
}

func (s *Server) readNotifications(w http.ResponseWriter, r *http.Request, user *User) {
	_, _ = s.db.Exec(`UPDATE notifications SET is_read=1 WHERE user_id=?`, user.ID)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) search(w http.ResponseWriter, r *http.Request, user *User) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" || len(q) > 100 {
		writeJSON(w, 200, map[string]any{"users": []User{}, "posts": []Post{}})
		return
	}
	like := "%" + strings.ReplaceAll(strings.ReplaceAll(q, "%", `\%`), "_", `\_`) + "%"
	users := []User{}
	if rows, err := s.db.Query(`SELECT `+userCols+` FROM users u WHERE u.is_banned=0 AND (u.name LIKE ? ESCAPE '\' OR u.username LIKE ? ESCAPE '\' OR u.bio LIKE ? ESCAPE '\' OR u.location LIKE ? ESCAPE '\') ORDER BY u.name LIMIT 50`, like, like, like, like); err == nil {
		for rows.Next() {
			if u, err := scanUser(rows); err == nil {
				u.Email = ""
				u.Friend = s.friendStatus(user.ID, u.ID)
				s.enrichFollow(&u, user)
				users = append(users, u)
			}
		}
		rows.Close()
	}
	posts, _ := s.fetchPosts(user, `WHERE (p.body LIKE ? ESCAPE '\' OR p.title LIKE ? ESCAPE '\') AND `+visibleClause,
		append([]any{like, like}, visibleArgs(user.ID)...)...)
	if posts == nil {
		posts = []Post{}
	}
	writeJSON(w, 200, map[string]any{"users": users, "posts": posts})
}

func (s *Server) listShouts(w http.ResponseWriter, r *http.Request, user *User) {
	rows, err := s.db.Query(`SELECT s.id,s.author_id,u.name,s.body,s.created_at FROM shouts s
JOIN users u ON u.id=s.author_id ORDER BY s.id DESC LIMIT 50`)
	if err != nil {
		fail(w, 500, "could not load shoutbox")
		return
	}
	defer rows.Close()
	out := []Shout{}
	for rows.Next() {
		var sh Shout
		if err := rows.Scan(&sh.ID, &sh.AuthorID, &sh.Author, &sh.Body, &sh.CreatedAt); err == nil {
			out = append(out, sh)
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) createShout(w http.ResponseWriter, r *http.Request, user *User) {
	var in struct{ Body string }
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.Body) == "" || len(in.Body) > 300 {
		fail(w, 400, "shout must be 1-300 characters")
		return
	}
	if !s.checkContentGuards(w, r, user, "shout", in.Body) {
		return
	}
	if _, err := s.db.Exec(`INSERT INTO shouts(author_id,body) VALUES(?,?)`, user.ID, strings.TrimSpace(in.Body)); err != nil {
		fail(w, 500, "could not shout")
		return
	}
	writeJSON(w, 201, map[string]bool{"ok": true})
}

func (s *Server) adminBan(w http.ResponseWriter, r *http.Request, user *User) {
	if !user.IsAdmin {
		fail(w, 403, "admins only")
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if id == user.ID {
		fail(w, 400, "you cannot ban yourself")
		return
	}
	var in struct {
		Banned bool `json:"banned"`
	}
	_ = readJSON(r, &in)
	banned := 0
	if in.Banned {
		banned = 1
	}
	var targetAdmin int
	if err := s.db.QueryRow(`SELECT is_admin FROM users WHERE id=?`, id).Scan(&targetAdmin); err != nil {
		fail(w, 404, "user not found")
		return
	}
	if banned == 1 && targetAdmin == 1 {
		fail(w, 403, "admins cannot be banned")
		return
	}
	res, err := s.db.Exec(`UPDATE users SET is_banned=? WHERE id=?`, banned, id)
	if err != nil {
		fail(w, 500, "could not update user")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		fail(w, 404, "user not found")
		return
	}
	if banned == 1 {
		_, _ = s.db.Exec(`DELETE FROM sessions WHERE user_id=?`, id)
	}
	action := "user.unban"
	if banned == 1 {
		action = "user.ban"
	}
	s.recordAdminAudit(user.ID, action, "user", id, "", r)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func Run() error {
	s, err := New()
	if err != nil {
		return err
	}
	s.startAutopilotScheduler() // weekly jobs digest + job-match alerts
	addr := env("ADDR", "127.0.0.1:8080")
	log.Printf("KudiCircle listening on %s", addr)
	server := &http.Server{
		Addr: addr, Handler: s.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		// Generous enough for 16MB delivery uploads on slow links;
		// no websockets/SSE/long-polling endpoints exist to break.
		ReadTimeout:    2 * time.Minute,
		WriteTimeout:   2 * time.Minute,
		IdleTimeout:    2 * time.Minute,
		MaxHeaderBytes: 1 << 20,
	}
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve: %w", err)
	}
	return nil
}
