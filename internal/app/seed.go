package app

// Idempotent demo-content seed for KudiCircle.
//
// Enable it either way:
//   - SEED_DEMO=true in the environment: New() seeds after migrations on
//     every startup (a seed error is logged and startup continues — see
//     newServer in app.go for why that is safe).
//   - `server -seed`: seeds once and exits 0 without serving (cmd/server).
//
// Everything seeded is clearly labelled demo content:
//   - users: emails *@demo.kudicircle.local, usernames demo_*, display
//     names suffixed "(Demo)", email_verified=1, never admin, and a random
//     unusable password (256-bit random value, bcrypt-hashed, discarded),
//     so demo accounts cannot be signed into.
//   - freelancer profiles, services, open jobs, and feed posts, all with
//     "(Demo)" in their titles/headlines.
//   - test-mode wallet balances, credited ONLY through postLedger with
//     kind 'demo_seed_deposit' (external -> user net + platform fee, the
//     same shape as the deposit handler), memo carrying a stable seed key
//     "seed:v1:<username>".
//
// Idempotency: the whole seed runs in ONE transaction (BEGIN IMMEDIATE via
// _txlock=immediate), so concurrent seeds serialise and a failure rolls
// back everything — there is no partial seed state. Existing demo users
// are recognised by exact email+username pair and reused; profiles use
// ON CONFLICT DO NOTHING; services/jobs/posts are keyed by owner+title;
// a wallet is credited only if no prior 'demo_seed_deposit' transaction
// exists for that actor+memo. Running it twice changes nothing.
//
// Real users are never overwritten: if a demo email or username already
// belongs to a different (non-demo) account, that demo user — and only
// that one — is skipped entirely.
//
// Removing demo content later: demo rows are identifiable by
// email LIKE '%@demo.kudicircle.local' (users) and the seed memo/kind
// above (ledger). The ledger is append-only, so do NOT delete ledger
// rows or demo users (ledger_transactions.actor_id, contracts, reviews
// etc. reference them). Instead: ban the demo users (is_banned=1 — this
// hides them from the landing API, directory, services and jobs), delete
// their sessions, pause their services and close their jobs, and, if the
// test balances should also be unwound, post reversing ledger entries
// (kind e.g. 'demo_seed_reversal': user net + platform fee -> external)
// for each original 'demo_seed_deposit'. A reversal can only debit what
// is still there — if demo funds were spent into contracts/escrow, settle
// or leave those balances; postLedger refuses to drive a user account
// negative. Exact removal SQL is documented in the README.

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	demoEmailDomain = "@demo.kudicircle.local"
	demoSeedKind    = "demo_seed_deposit"
	// demoSeedKeyPrefix versions the seed content. Bump the version (and
	// the memo) only if demo wallets must be credited again under new
	// terms; content rows are keyed by owner+title regardless.
	demoSeedKeyPrefix = "seed:v1:"
)

type demoService struct {
	Title        string
	Description  string
	Skills       []string
	PriceKobo    int64
	DeliveryDays int
}

type demoJob struct {
	Title       string
	Description string
	Skills      []string
	BudgetKobo  int64
	DeadlineIn  int // days from first seed; existing jobs are not updated
}

type demoUser struct {
	Username string
	Name     string // already suffixed "(Demo)"
	Bio      string
	Location string
	Status   string
	// Freelancer profile; empty Headline means a client-only demo user.
	Headline     string
	About        string
	Skills       []string
	Availability string
	Services     []demoService
	Jobs         []demoJob
	PostTitle    string
	PostBody     string
	// Gross test-money deposit in kobo; the deposit fee is taken from
	// fee_settings exactly like a normal deposit, so the wallet receives
	// gross-fee and the platform receives the fee.
	WalletGrossKobo int64
}

// demoUsers is the full seed catalogue: 6 users (5 freelancers + 1
// client), 6 services, 4 open jobs, 6 feed posts.
var demoUsers = []demoUser{
	{
		Username: "demo_ada", Name: "Adaeze Okafor (Demo)",
		Bio: "Demo account. Brand designer helping startups look established from day one.", Location: "Lagos, Nigeria",
		Status:   "Booking brand projects",
		Headline: "Logo & brand identity designer (Demo)",
		About:    "Demo profile. I design logos, colour systems and simple brand guides for early-stage businesses.",
		Skills:   []string{"Logo Design", "Branding", "Illustrator"}, Availability: "available",
		Services: []demoService{{
			Title: "Logo & brand identity pack (Demo)", PriceKobo: 45_000 * 100, DeliveryDays: 5,
			Description: "Demo service. Primary logo, alternate mark, colour palette, font pairing and a one-page brand guide.",
			Skills:      []string{"Logo Design", "Branding"},
		}},
		Jobs: []demoJob{{
			Title: "Edit a 60-second launch video (Demo)", BudgetKobo: 70_000 * 100, DeadlineIn: 14,
			Description: "Demo job. We have raw phone footage and a logo; need a punchy 60s cut with captions for social media.",
			Skills:      []string{"Video Editing"},
		}},
		PostTitle:       "New brand pack slots open (Demo)",
		PostBody:        "Demo post: I have two logo & brand identity slots open this month. Message me with your business name and vibe, and I will sketch first directions within 48 hours.",
		WalletGrossKobo: 50_000 * 100,
	},
	{
		Username: "demo_tunde", Name: "Tunde Bello (Demo)",
		Bio: "Demo account. Frontend developer building fast marketing sites for startups.", Location: "Abuja, Nigeria",
		Status:   "Shipping landing pages",
		Headline: "React & TypeScript developer (Demo)",
		About:    "Demo profile. I build responsive landing pages and small web apps with React, TypeScript and Tailwind.",
		Skills:   []string{"React", "TypeScript", "Tailwind"}, Availability: "available",
		Services: []demoService{
			{
				Title: "Startup landing page in React (Demo)", PriceKobo: 120_000 * 100, DeliveryDays: 7,
				Description: "Demo service. One-page marketing site: hero, features, pricing, FAQ and a working contact/WhatsApp call to action.",
				Skills:      []string{"React", "TypeScript", "Tailwind"},
			},
			{
				Title: "Fix & speed up your React site (Demo)", PriceKobo: 40_000 * 100, DeliveryDays: 3,
				Description: "Demo service. Bug fixes, layout repairs and performance pass on an existing React site.",
				Skills:      []string{"React", "Debugging"},
			},
		},
		PostTitle:       "Landing page teardown offer (Demo)",
		PostBody:        "Demo post: drop your startup's landing page link and I will reply with three quick wins for speed and conversions. No pitch, just feedback.",
		WalletGrossKobo: 80_000 * 100,
	},
	{
		Username: "demo_fatima", Name: "Fatima Sani (Demo)",
		Bio: "Demo account. Copywriter for websites, product pages and email.", Location: "Kano, Nigeria",
		Status:   "Writing website copy",
		Headline: "Website & product copywriter (Demo)",
		About:    "Demo profile. Clear, honest copy that explains what you sell and why it matters, in your customer's words.",
		Skills:   []string{"Copywriting", "SEO", "Email"}, Availability: "available",
		Services: []demoService{{
			Title: "Website copywriting, 5 pages (Demo)", PriceKobo: 35_000 * 100, DeliveryDays: 4,
			Description: "Demo service. Home, about, services, pricing and contact copy, plus headline options for each page.",
			Skills:      []string{"Copywriting", "SEO"},
		}},
		PostTitle:       "Your headline is doing too much (Demo)",
		PostBody:        "Demo post: if your homepage headline needs a second sentence to explain it, it is two headlines fighting. Pick the customer outcome and let the subheading carry the detail.",
		WalletGrossKobo: 30_000 * 100,
	},
	{
		Username: "demo_chidi", Name: "Chidi Eze (Demo)",
		Bio: "Demo account. Video editor for product demos and social clips.", Location: "Enugu, Nigeria",
		Status:   "Editing product videos",
		Headline: "Video editor & motion designer (Demo)",
		About:    "Demo profile. I cut product demos, testimonials and short social videos with captions and clean sound.",
		Skills:   []string{"Video Editing", "Motion Graphics", "Captions"}, Availability: "busy",
		Services: []demoService{{
			Title: "60-second product video edit (Demo)", PriceKobo: 60_000 * 100, DeliveryDays: 5,
			Description: "Demo service. One polished 60s edit from your footage: cuts, captions, logo sting and music, in 16:9 and 9:16.",
			Skills:      []string{"Video Editing", "Captions"},
		}},
		PostTitle:       "Captions are not optional (Demo)",
		PostBody:        "Demo post: most social video is watched on mute. Burn in readable captions, keep them under two lines, and your completion rate will thank you.",
		WalletGrossKobo: 40_000 * 100,
	},
	{
		Username: "demo_zainab", Name: "Zainab Yusuf (Demo)",
		Bio: "Demo account. Founder hiring freelancers for a food-delivery startup.", Location: "Kaduna, Nigeria",
		Status: "Hiring for launch",
		Jobs: []demoJob{
			{
				Title: "Design a logo for a food-delivery startup (Demo)", BudgetKobo: 50_000 * 100, DeadlineIn: 10,
				Description: "Demo job. Friendly, bold logo for a Kaduna food-delivery brand. Need vector files and a simple colour palette.",
				Skills:      []string{"Logo Design", "Branding"},
			},
			{
				Title: "Build a booking page for a salon (Demo)", BudgetKobo: 150_000 * 100, DeadlineIn: 21,
				Description: "Demo job. Mobile-first booking page with service list, time slots and WhatsApp confirmation.",
				Skills:      []string{"React", "Web Design"},
			},
		},
		PostTitle:       "Hiring for our launch (Demo)",
		PostBody:        "Demo post: we are getting a food-delivery startup ready to launch and hiring for logo design and a booking page. Check the open jobs and send a proposal!",
		WalletGrossKobo: 200_000 * 100,
	},
	{
		Username: "demo_emeka", Name: "Emeka Nwosu (Demo)",
		Bio: "Demo account. Data analyst turning messy spreadsheets into decisions.", Location: "Port Harcourt, Nigeria",
		Status:   "Building dashboards",
		Headline: "Data analyst — Excel & Sheets dashboards (Demo)",
		About:    "Demo profile. Sales and operations dashboards, cleaned data and simple weekly reports you can actually read.",
		Skills:   []string{"Excel", "Google Sheets", "Data Analysis"}, Availability: "available",
		Services: []demoService{{
			Title: "Sales dashboard in Excel/Sheets (Demo)", PriceKobo: 55_000 * 100, DeliveryDays: 6,
			Description: "Demo service. A tidy dashboard from your sales sheet: revenue, top products, repeat customers and a weekly summary tab.",
			Skills:      []string{"Excel", "Data Analysis"},
		}},
		Jobs: []demoJob{{
			Title: "Write product descriptions for 20 items (Demo)", BudgetKobo: 30_000 * 100, DeadlineIn: 7,
			Description: "Demo job. Short, benefit-led descriptions (40-60 words each) for 20 household products. Tone guide provided.",
			Skills:      []string{"Copywriting"},
		}},
		PostTitle:       "Your spreadsheet already knows (Demo)",
		PostBody:        "Demo post: before buying new software, check your sales sheet — your top 5 products and repeat customers are usually hiding in plain sight. Happy to show you where to look.",
		WalletGrossKobo: 25_000 * 100,
	},
}

// SeedResult reports what one seed run actually created (all zeros on a
// repeat run), for startup logs and the -seed command.
type SeedResult struct {
	UsersCreated    int
	UsersSkipped    int // demo identity collided with a non-demo account
	ProfilesCreated int
	ServicesCreated int
	JobsCreated     int
	PostsCreated    int
	WalletsCredited int
	NetCreditedKobo int64 // sum credited to demo wallets (gross minus fees)
}

func (r SeedResult) String() string {
	return fmt.Sprintf("users +%d (skipped %d), profiles +%d, services +%d, jobs +%d, posts +%d, wallets credited %d (net %d kobo)",
		r.UsersCreated, r.UsersSkipped, r.ProfilesCreated, r.ServicesCreated, r.JobsCreated, r.PostsCreated, r.WalletsCredited, r.NetCreditedKobo)
}

// SeedDemo is the entry point for `server -seed`: open the database
// (migrations included, SEED_DEMO itself ignored so the seed runs exactly
// once here), seed, log the result, and return. It never serves HTTP.
func SeedDemo() error {
	s, err := newServer(false)
	if err != nil {
		return err
	}
	defer s.db.Close()
	result, err := s.seedDemoContent()
	if err != nil {
		return fmt.Errorf("seed demo content: %w", err)
	}
	log.Printf("demo seed complete: %s", result)
	return nil
}

// seedDemoContent inserts any missing demo content in one transaction.
// Safe to run repeatedly and concurrently (BEGIN IMMEDIATE serialises).
func (s *Server) seedDemoContent() (SeedResult, error) {
	var result SeedResult

	// Hash random unusable passwords only for demo users that do not exist
	// yet, and do it before opening the transaction so bcrypt does not hold
	// the write lock. Existence is re-checked inside the transaction.
	hashes := map[string]string{}
	for _, spec := range demoUsers {
		var n int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE email=? OR username=?`,
			spec.Username+demoEmailDomain, spec.Username).Scan(&n)
		if n > 0 {
			continue
		}
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return result, err
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(hex.EncodeToString(raw)), bcrypt.DefaultCost)
		if err != nil {
			return result, err
		}
		hashes[spec.Username] = string(hash) // raw password is discarded
	}

	tx, err := s.db.Begin()
	if err != nil {
		return result, err
	}
	defer tx.Rollback()

	fees, err := s.feeSettingsTx(tx)
	if err != nil {
		return result, fmt.Errorf("fee settings: %w", err)
	}

	for _, spec := range demoUsers {
		userID, created, skipped, err := seedDemoUser(tx, spec, hashes[spec.Username])
		if err != nil {
			return result, err
		}
		if skipped {
			result.UsersSkipped++
			log.Printf("demo seed: skipping %s — email or username belongs to a non-demo account", spec.Username)
			continue
		}
		if created {
			result.UsersCreated++
		}

		if spec.Headline != "" {
			res, err := tx.Exec(`INSERT INTO freelancer_profiles(user_id,headline,about,skills_json,availability)
				VALUES(?,?,?,?,?) ON CONFLICT(user_id) DO NOTHING`,
				userID, spec.Headline, spec.About, skillsJSON(spec.Skills), spec.Availability)
			if err != nil {
				return result, err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				result.ProfilesCreated++
			}
		}

		for _, svc := range spec.Services {
			var n int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM services WHERE freelancer_id=? AND title=?`,
				userID, svc.Title).Scan(&n); err != nil {
				return result, err
			}
			if n > 0 {
				continue
			}
			if _, err := tx.Exec(`INSERT INTO services(freelancer_id,title,description,skills_json,price_kobo,delivery_days,status)
				VALUES(?,?,?,?,?,?,'active')`,
				userID, svc.Title, svc.Description, skillsJSON(svc.Skills), svc.PriceKobo, svc.DeliveryDays); err != nil {
				return result, err
			}
			result.ServicesCreated++
		}

		for _, job := range spec.Jobs {
			var n int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM jobs WHERE client_id=? AND title=?`,
				userID, job.Title).Scan(&n); err != nil {
				return result, err
			}
			if n > 0 {
				continue
			}
			deadline := time.Now().UTC().AddDate(0, 0, job.DeadlineIn).Format("2006-01-02")
			if _, err := tx.Exec(`INSERT INTO jobs(client_id,title,description,skills_json,budget_kobo,deadline,status)
				VALUES(?,?,?,?,?,?,'open')`,
				userID, job.Title, job.Description, skillsJSON(job.Skills), job.BudgetKobo, deadline); err != nil {
				return result, err
			}
			result.JobsCreated++
		}

		if spec.PostTitle != "" {
			var n int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM posts WHERE author_id=? AND title=?`,
				userID, spec.PostTitle).Scan(&n); err != nil {
				return result, err
			}
			if n == 0 {
				if _, err := tx.Exec(`INSERT INTO posts(author_id,title,body,type,audience)
					VALUES(?,?,?,'post','public')`, userID, spec.PostTitle, spec.PostBody); err != nil {
					return result, err
				}
				result.PostsCreated++
			}
		}

		// Wallet: credit once, through the ledger only, in the same shape
		// as the deposit handler (external -> user net + platform fee).
		memo := "Demo seed deposit [" + demoSeedKeyPrefix + spec.Username + "]"
		var credited int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM ledger_transactions
			WHERE kind=? AND actor_id=? AND memo=?`, demoSeedKind, userID, memo).Scan(&credited); err != nil {
			return result, err
		}
		if credited == 0 && spec.WalletGrossKobo > 0 {
			fee := feeFromBps(spec.WalletGrossKobo, fees.DepositBps)
			if _, err := postLedger(tx, demoSeedKind, userID, 0, spec.WalletGrossKobo, fee, memo, []ledgerEntry{
				{acctExternal, -spec.WalletGrossKobo},
				{userAccount(userID), spec.WalletGrossKobo - fee},
				{acctPlatform, fee},
			}); err != nil {
				return result, fmt.Errorf("credit demo wallet %s: %w", spec.Username, err)
			}
			result.WalletsCredited++
			result.NetCreditedKobo += spec.WalletGrossKobo - fee
		}
	}

	if err := tx.Commit(); err != nil {
		return SeedResult{}, err
	}
	return result, nil
}

// seedDemoUser resolves one demo identity inside tx. It returns the user
// id, whether it was just created, or skipped=true when the demo email or
// username already belongs to a different account (never overwritten).
func seedDemoUser(tx *sql.Tx, spec demoUser, passwordHash string) (id int64, created, skipped bool, err error) {
	email := spec.Username + demoEmailDomain

	var byEmailID int64
	var byEmailUsername string
	err = tx.QueryRow(`SELECT id,username FROM users WHERE email=?`, email).Scan(&byEmailID, &byEmailUsername)
	if err != nil && err != sql.ErrNoRows {
		return 0, false, false, err
	}
	var byUsernameID int64
	var byUsernameEmail string
	err = tx.QueryRow(`SELECT id,email FROM users WHERE username=?`, spec.Username).Scan(&byUsernameID, &byUsernameEmail)
	if err != nil && err != sql.ErrNoRows {
		return 0, false, false, err
	}

	switch {
	case byEmailID != 0 && byEmailUsername == spec.Username:
		return byEmailID, false, false, nil // our demo user from an earlier seed
	case byEmailID != 0 || byUsernameID != 0:
		// Email taken by another username, or username taken by another
		// email: a real (non-demo) account owns part of this identity.
		return 0, false, true, nil
	}

	if passwordHash == "" {
		// User appeared between the pre-check and the transaction but was
		// then removed, or the pre-check raced another seed that rolled
		// back. Generate the hash now rather than inserting a weak one.
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return 0, false, false, err
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(hex.EncodeToString(raw)), bcrypt.DefaultCost)
		if err != nil {
			return 0, false, false, err
		}
		passwordHash = string(hash)
	}
	res, err := tx.Exec(`INSERT INTO users(email,name,password_hash,bio,location,status,username,email_verified,is_admin,is_banned)
		VALUES(?,?,?,?,?,?,?,1,0,0)`,
		email, spec.Name, passwordHash, spec.Bio, spec.Location, spec.Status, spec.Username)
	if err != nil {
		return 0, false, false, err
	}
	id, err = res.LastInsertId()
	return id, true, false, err
}
