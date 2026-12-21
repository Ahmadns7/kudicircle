package app

// Fun hub: daily check-in streak, daily quiz, Daily Bonus Wheel,
// weekly challenges, one-time achievements and a weekly leaderboard.
//
// Points ("Kudi Points") are a closed, non-withdrawable score: there
// is deliberately NO endpoint that converts, transfers or spends them,
// and they never touch the wallet/ledger money tables (Paystack payments
// stays exactly as it was). Every award is decided server-side and
// written once to kudi_points_ledger, whose UNIQUE(user_id, kind, ref)
// constraint is the idempotency key (ref = WAT day for daily actions,
// week-start for weekly challenges, the achievement key for one-offs),
// so retries, double-taps and races can never double-award.
//
// Days are West Africa Time (UTC+1, no DST) calendar days, matching
// where most members live. The leaderboard excludes test accounts
// (is_test), demo seed accounts, banned and deactivated accounts.

import (
	"crypto/rand"
	"database/sql"
	"fmt"
	"math/big"
	"net/http"
	"time"
)

var watZone = time.FixedZone("WAT", 60*60)

func watToday(now time.Time) string {
	return now.In(watZone).Format("2006-01-02")
}

// watWeekStart returns the Monday (WAT) of the week containing now,
// as a WAT date string, plus the UTC timestamp bounds of that week
// for comparing against created_at columns (stored in UTC).
func watWeek(now time.Time) (startDay, startUTC, endUTC string) {
	w := now.In(watZone)
	monday := time.Date(w.Year(), w.Month(), w.Day(), 0, 0, 0, 0, watZone)
	// Go: Sunday=0 … Saturday=6; shift back to Monday.
	offset := (int(w.Weekday()) + 6) % 7
	monday = monday.AddDate(0, 0, -offset)
	return monday.Format("2006-01-02"),
		monday.UTC().Format("2006-01-02 15:04:05"),
		monday.AddDate(0, 0, 7).UTC().Format("2006-01-02 15:04:05")
}

func (s *Server) migrateFun() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS kudi_points_ledger(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind TEXT NOT NULL,
  ref TEXT NOT NULL,
  points INTEGER NOT NULL,
  day TEXT NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  UNIQUE(user_id, kind, ref)
);
CREATE INDEX IF NOT EXISTS idx_points_day ON kudi_points_ledger(day, user_id);
CREATE INDEX IF NOT EXISTS idx_points_user ON kudi_points_ledger(user_id, kind);
CREATE TABLE IF NOT EXISTS fun_quiz_answers(
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  day TEXT NOT NULL,
  question_id TEXT NOT NULL,
  choice INTEGER NOT NULL,
  correct INTEGER NOT NULL DEFAULT 0,
  points INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(user_id, day)
);
CREATE TABLE IF NOT EXISTS fun_wheel_spins(
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  day TEXT NOT NULL,
  segment INTEGER NOT NULL,
  points INTEGER NOT NULL,
  created_at TEXT NOT NULL DEFAULT (datetime('now')),
  PRIMARY KEY(user_id, day)
);`)
	return err
}

func (s *Server) registerFunRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/fun", s.requireAuth(s.funHub))
	mux.HandleFunc("POST /api/fun/checkin", s.requireAuth(s.funCheckin))
	mux.HandleFunc("POST /api/fun/quiz/answer", s.requireAuth(s.funQuizAnswer))
	mux.HandleFunc("POST /api/fun/wheel/spin", s.requireAuth(s.funWheelSpin))
	mux.HandleFunc("POST /api/fun/challenges/{key}/claim", s.requireAuth(s.funChallengeClaim))
	mux.HandleFunc("POST /api/fun/achievements/{key}/claim", s.requireAuth(s.funAchievementClaim))
}

// funGuard: CSRF origin check + per-user rate limit for award POSTs.
func (s *Server) funGuard(w http.ResponseWriter, r *http.Request, user *User, route string) bool {
	if !checkOrigin(r) {
		fail(w, 403, "cross-origin request blocked")
		return false
	}
	if !s.rateLimitMoney(user.ID, "fun:"+route) {
		fail(w, 429, "too many requests, slow down")
		return false
	}
	return true
}

// awardPoints inserts one ledger row inside tx. Returns false (no
// error) when the unique constraint says this award already happened.
func awardPoints(tx *sql.Tx, userID int64, kind, ref, day string, points int) (bool, error) {
	res, err := tx.Exec(`INSERT INTO kudi_points_ledger(user_id,kind,ref,points,day)
		VALUES(?,?,?,?,?) ON CONFLICT(user_id,kind,ref) DO NOTHING`,
		userID, kind, ref, points, day)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

func (s *Server) funTotals(userID int64, weekStart, today string) (total, week int) {
	_ = s.db.QueryRow(`SELECT COALESCE(SUM(points),0),
		COALESCE(SUM(CASE WHEN day>=? AND day<=? THEN points ELSE 0 END),0)
		FROM kudi_points_ledger WHERE user_id=?`, weekStart, today, userID).Scan(&total, &week)
	return total, week
}

// checkinDays returns the set of WAT days the user has checked in.
func (s *Server) checkinDays(userID int64) map[string]bool {
	days := map[string]bool{}
	rows, err := s.db.Query(`SELECT day FROM kudi_points_ledger
		WHERE user_id=? AND kind='checkin'`, userID)
	if err != nil {
		return days
	}
	defer rows.Close()
	for rows.Next() {
		var d string
		if rows.Scan(&d) == nil {
			days[d] = true
		}
	}
	return days
}

// streaks computes (current, best) streak lengths from check-in days.
// Current counts back from today, or from yesterday when today is not
// checked in yet (streak still alive until WAT midnight).
func streaks(days map[string]bool, today string) (current, best int) {
	parse := func(d string) time.Time {
		t, _ := time.ParseInLocation("2006-01-02", d, watZone)
		return t
	}
	for d := range days {
		// Only measure runs from their first day.
		if days[parse(d).AddDate(0, 0, -1).Format("2006-01-02")] {
			continue
		}
		n := 0
		for cur := parse(d); days[cur.Format("2006-01-02")]; cur = cur.AddDate(0, 0, 1) {
			n++
		}
		if n > best {
			best = n
		}
	}
	start := parse(today)
	if !days[today] {
		start = start.AddDate(0, 0, -1)
	}
	for days[start.Format("2006-01-02")] {
		current++
		start = start.AddDate(0, 0, -1)
	}
	return current, best
}

// --- Daily quiz bank (rotates by WAT day; answer key never leaves
// the server until the member has answered) ---

type funQuestion struct {
	ID        string
	Question  string
	QuestionH string
	Options   []string
	OptionsH  []string
	Correct   int
}

var funQuizBank = []funQuestion{
	{"q-capital", "What is the capital of Nigeria?", "Menene babban birnin Najeriya?",
		[]string{"Lagos", "Abuja", "Kano", "Ibadan"}, []string{"Legas", "Abuja", "Kano", "Ibadan"}, 1},
	{"q-kudi", "In Hausa, what does “kudi” mean?", "A Hausa, menene ma'anar “kudi”?",
		[]string{"Friend", "Market", "Money", "Journey"}, []string{"Aboki", "Kasuwa", "Kudi (money)", "Tafiya"}, 2},
	{"q-escrow", "What does escrow do in a freelance contract?", "Me escrow ke yi a kwangilar aiki?",
		[]string{"Holds payment safely until work is delivered", "Doubles the price", "Hides the job", "Pays before work starts"},
		[]string{"Yana rike kudin lafiya har a gama aikin", "Yana ninka farashin", "Yana boye aikin", "Yana biya kafin a fara aiki"}, 0},
	{"q-password", "Which password is strongest?", "Wace kalmar sirri ce mafi karfi?",
		[]string{"password123", "Your birthday", "A long phrase with numbers & symbols", "Your phone number"},
		[]string{"password123", "Ranar haihuwarka", "Jimla mai tsawo da lambobi da alamomi", "Lambar wayarka"}, 2},
	{"q-naira", "How many kobo make one naira?", "Kobo nawa ke yin naira daya?",
		[]string{"10", "50", "100", "1000"}, []string{"10", "50", "100", "1000"}, 2},
	{"q-scam", "A stranger offers to double your money if you send some first. You should…", "Wani bako ya ce zai ninka kudinka idan ka tura masa. Ya kamata ka…",
		[]string{"Send quickly", "Refuse — it is a classic scam", "Send half", "Ask for a bigger offer"},
		[]string{"Tura da sauri", "Ki — yaudara ce ta saba", "Tura rabi", "Nemi karin tayi"}, 1},
	{"q-profile", "What helps clients trust your profile most?", "Me ke taimakawa kwastomomi su amince da bayanan ka?",
		[]string{"A complete profile with real work samples", "No photo", "Copying someone else's work", "Many emojis"},
		[]string{"Cikakken bayani da misalan aiki na gaske", "Babu hoto", "Kwafin aikin wani", "Emoji da yawa"}, 0},
	{"q-river", "Which is the longest river in Africa?", "Wane kogi ne mafi tsawo a Afirka?",
		[]string{"Niger", "Nile", "Congo", "Zambezi"}, []string{"Neja", "Nilu", "Kongo", "Zambezi"}, 1},
	{"q-twofa", "Two-factor authentication (2FA) protects you by…", "Tabbatarwa ta matakai biyu (2FA) tana kare ka ta…",
		[]string{"Making passwords shorter", "Asking for a second code only you have", "Sharing your account", "Removing your email"},
		[]string{"Gajarta kalmar sirri", "Neman lamba ta biyu da kai kadai ke da ita", "Raba asusunka", "Cire imel dinka"}, 1},
	{"q-savings", "A good first savings habit is…", "Kyakkyawar dabi'ar ajiya ta farko ita ce…",
		[]string{"Save what is left after spending", "Save a small fixed amount regularly", "Borrow to save", "Wait for a windfall"},
		[]string{"Ajiye abin da ya rage bayan kashewa", "Ajiye karamin adadi akai-akai", "Aro don ajiya", "Jiran arziki kwatsam"}, 1},
	{"q-kano", "Kano is famous in history for…", "Kano ta shahara a tarihi da…",
		[]string{"Trade and dye pits", "Snow", "Ocean ports", "Desert racing"},
		[]string{"Kasuwanci da rini", "Kankara", "Tashoshin teku", "Tsere a hamada"}, 0},
	{"q-invoice", "Before paying an invoice, you should…", "Kafin ka biya invoice, ya kamata ka…",
		[]string{"Check the amount and who it is from", "Pay twice to be safe", "Ignore the details", "Share your PIN"},
		[]string{"Duba adadin da wanda ya aiko", "Biya sau biyu", "Yin watsi da bayanai", "Raba PIN dinka"}, 0},
	{"q-greeting", "How do you say “good morning” in Hausa?", "Yaya ake cewa “good morning” a Hausa?",
		[]string{"Barka da dare", "Ina kwana", "Sai an jima", "Na gode"}, []string{"Barka da dare", "Ina kwana", "Sai an jima", "Na gode"}, 1},
	{"q-contract", "A clear freelance agreement should include…", "Yarjejeniyar aiki mai kyau ya kamata ta hada da…",
		[]string{"Scope, price and deadline", "Only the price", "Nothing in writing", "Your bank PIN"},
		[]string{"Aikin, farashi da wa'adi", "Farashi kawai", "Babu rubutu", "PIN din bankinka"}, 0},
}

func funQuestionForDay(day string) funQuestion {
	t, err := time.ParseInLocation("2006-01-02", day, watZone)
	if err != nil {
		return funQuizBank[0]
	}
	epochDays := int(t.Unix() / 86400)
	idx := ((epochDays % len(funQuizBank)) + len(funQuizBank)) % len(funQuizBank)
	return funQuizBank[idx]
}

// --- Challenges & achievements (verified server-side from real
// actions; claim once per week / once ever via the ledger) ---

type funChallenge struct {
	Key, Title, TitleH, Hint, HintH string
	Target, Points                  int
}

var funChallenges = []funChallenge{
	{"post_week", "Share a post this week", "Yi post a wannan makon",
		"Post once in the feed or a group", "Yi post daya a feed ko rukuni", 1, 20},
	{"comments_week", "Join 3 conversations", "Shiga tattaunawa 3",
		"Comment on other members' posts", "Yi tsokaci a post din wasu", 3, 15},
	{"follow_week", "Follow someone new", "Bi wani sabo",
		"Follow a member you are not following yet", "Bi memba da ba ka bi ba tukuna", 1, 10},
	{"checkin3_week", "Check in 3 days this week", "Shiga kwana 3 a wannan makon",
		"Daily check-ins build your streak", "Shiga kullum yana gina streak dinka", 3, 15},
}

type funAchievement struct {
	Key, Title, TitleH, Hint, HintH string
	Points                          int
}

var funAchievements = []funAchievement{
	{"first_post", "First post", "Post na farko", "Share your first post", "Yi post dinka na farko", 20},
	{"profile_complete", "Profile complete", "Bayani ya cika", "Add bio, location and a photo", "Saka bio, wuri da hoto", 25},
	{"first_friend", "First friend", "Aboki na farko", "Become friends with a member", "Yi abota da memba", 15},
	{"streak_7", "7-day streak", "Streak na kwana 7", "Check in 7 days in a row", "Shiga kwana 7 a jere", 50},
	{"quiz_5", "Quiz star", "Tauraron tambayoyi", "Answer 5 daily quizzes correctly", "Amsa tambayoyi 5 daidai", 40},
}

// challengeProgress counts the real action behind a challenge this week.
func (s *Server) challengeProgress(userID int64, key, weekStart, startUTC, endUTC string) int {
	var n int
	switch key {
	case "post_week":
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM posts WHERE author_id=?
			AND created_at>=? AND created_at<?`, userID, startUTC, endUTC).Scan(&n)
	case "comments_week":
		// Only comments on other people's posts — no self-farming.
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM comments c JOIN posts p ON p.id=c.post_id
			WHERE c.author_id=? AND p.author_id<>c.author_id
			AND c.created_at>=? AND c.created_at<?`, userID, startUTC, endUTC).Scan(&n)
	case "follow_week":
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM follows f JOIN users u ON u.id=f.followee_id
			WHERE f.follower_id=? AND f.created_at>=? AND f.created_at<?
			AND u.is_test=0 AND u.is_banned=0 AND u.deactivated_at=''
			AND lower(u.email) NOT LIKE '%@demo.kudicircle.local'`,
			userID, startUTC, endUTC).Scan(&n)
	case "checkin3_week":
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM kudi_points_ledger
			WHERE user_id=? AND kind='checkin' AND day>=?`, userID, weekStart).Scan(&n)
	}
	return n
}

func (s *Server) achievementDone(userID int64, key, today string) bool {
	var n int
	switch key {
	case "first_post":
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM posts WHERE author_id=?`, userID).Scan(&n)
		return n >= 1
	case "profile_complete":
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE id=?
			AND bio<>'' AND location<>'' AND avatar_url<>''`, userID).Scan(&n)
		return n >= 1
	case "first_friend":
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM friendships WHERE status='accepted'
			AND (requester_id=? OR addressee_id=?)`, userID, userID).Scan(&n)
		return n >= 1
	case "streak_7":
		_, best := streaks(s.checkinDays(userID), today)
		return best >= 7
	case "quiz_5":
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM fun_quiz_answers
			WHERE user_id=? AND correct=1`, userID).Scan(&n)
		return n >= 5
	}
	return false
}

func (s *Server) claimedKeys(userID int64, kind string) map[string]bool {
	out := map[string]bool{}
	rows, err := s.db.Query(`SELECT ref FROM kudi_points_ledger WHERE user_id=? AND kind=?`, userID, kind)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var ref string
		if rows.Scan(&ref) == nil {
			out[ref] = true
		}
	}
	return out
}

// --- Hub state ---

func (s *Server) funHub(w http.ResponseWriter, r *http.Request, user *User) {
	now := time.Now()
	today := watToday(now)
	weekStart, startUTC, endUTC := watWeek(now)
	total, week := s.funTotals(user.ID, weekStart, today)
	days := s.checkinDays(user.ID)
	current, best := streaks(days, today)

	q := funQuestionForDay(today)
	quiz := map[string]any{
		"id": q.ID, "question": q.Question, "questionHa": q.QuestionH,
		"options": q.Options, "optionsHa": q.OptionsH, "answered": false,
	}
	var choice, correct, qPoints int
	err := s.db.QueryRow(`SELECT choice,correct,points FROM fun_quiz_answers
		WHERE user_id=? AND day=?`, user.ID, today).Scan(&choice, &correct, &qPoints)
	if err == nil {
		quiz["answered"] = true
		quiz["myChoice"] = choice
		quiz["correct"] = correct == 1
		quiz["correctIndex"] = q.Correct
		quiz["pointsEarned"] = qPoints
		var answered, right int
		_ = s.db.QueryRow(`SELECT COUNT(*),COALESCE(SUM(correct),0)
			FROM fun_quiz_answers WHERE day=?`, today).Scan(&answered, &right)
		if answered > 0 {
			quiz["pctCorrect"] = right * 100 / answered
			quiz["answeredCount"] = answered
		}
	}

	wheel := map[string]any{"segments": funWheelSegments, "spunToday": false}
	var seg, wPoints int
	if err := s.db.QueryRow(`SELECT segment,points FROM fun_wheel_spins
		WHERE user_id=? AND day=?`, user.ID, today).Scan(&seg, &wPoints); err == nil {
		wheel["spunToday"] = true
		wheel["segment"] = seg
		wheel["pointsEarned"] = wPoints
	}

	claimedCh := s.claimedKeys(user.ID, "challenge")
	challenges := make([]map[string]any, 0, len(funChallenges))
	for _, c := range funChallenges {
		prog := s.challengeProgress(user.ID, c.Key, weekStart, startUTC, endUTC)
		if prog > c.Target {
			prog = c.Target
		}
		challenges = append(challenges, map[string]any{
			"key": c.Key, "title": c.Title, "titleHa": c.TitleH,
			"hint": c.Hint, "hintHa": c.HintH, "target": c.Target,
			"progress": prog, "points": c.Points,
			"claimed": claimedCh[c.Key+":"+weekStart],
		})
	}
	claimedAch := s.claimedKeys(user.ID, "achievement")
	achievements := make([]map[string]any, 0, len(funAchievements))
	for _, a := range funAchievements {
		achievements = append(achievements, map[string]any{
			"key": a.Key, "title": a.Title, "titleHa": a.TitleH,
			"hint": a.Hint, "hintHa": a.HintH, "points": a.Points,
			"done":    s.achievementDone(user.ID, a.Key, today),
			"claimed": claimedAch[a.Key],
		})
	}

	writeJSON(w, 200, map[string]any{
		"day": today, "weekStart": weekStart,
		"points": total, "weekPoints": week,
		"streak": current, "bestStreak": best,
		"checkedInToday": days[today],
		"quiz":           quiz, "wheel": wheel,
		"challenges": challenges, "achievements": achievements,
		"leaderboard": s.funLeaderboard(user.ID, weekStart, today),
	})
}

// funLeaderboard: this week's top scorers. Test/demo/banned/
// deactivated accounts are excluded; the caller's own rank is
// included even outside the top 10 (unless they are excluded).
func (s *Server) funLeaderboard(meID int64, weekStart, today string) map[string]any {
	const eligible = `u.is_test=0 AND u.is_banned=0 AND u.deactivated_at=''
		AND lower(u.email) NOT LIKE '%@demo.kudicircle.local'
		AND lower(u.username) NOT LIKE 'demo\_%' ESCAPE '\'`
	rows, err := s.db.Query(`SELECT u.id,u.name,u.username,u.avatar_url,
		SUM(l.points) AS pts
		FROM kudi_points_ledger l JOIN users u ON u.id=l.user_id
		WHERE l.day>=? AND l.day<=? AND `+eligible+`
		GROUP BY u.id ORDER BY pts DESC, u.id ASC LIMIT 10`, weekStart, today)
	entries := []map[string]any{}
	myRank, myPoints := 0, 0
	if err == nil {
		defer rows.Close()
		rank := 0
		for rows.Next() {
			var id int64
			var name, username, avatar string
			var pts int
			if rows.Scan(&id, &name, &username, &avatar, &pts) != nil {
				continue
			}
			rank++
			entries = append(entries, map[string]any{
				"rank": rank, "userId": id, "name": name,
				"username": username, "avatarUrl": avatar, "points": pts,
				"isMe": id == meID,
			})
			if id == meID {
				myRank, myPoints = rank, pts
			}
		}
	}
	if myRank == 0 {
		// Rank among eligible scorers this week (0 = not ranked).
		_ = s.db.QueryRow(`SELECT COALESCE(SUM(points),0) FROM kudi_points_ledger
			WHERE user_id=? AND day>=? AND day<=?`, meID, weekStart, today).Scan(&myPoints)
		var eligibleMe int
		_ = s.db.QueryRow(`SELECT COUNT(*) FROM users u WHERE u.id=? AND `+eligible, meID).Scan(&eligibleMe)
		if myPoints > 0 && eligibleMe == 1 {
			var ahead int
			_ = s.db.QueryRow(`SELECT COUNT(*) FROM (
				SELECT l.user_id FROM kudi_points_ledger l JOIN users u ON u.id=l.user_id
				WHERE l.day>=? AND l.day<=? AND `+eligible+`
				GROUP BY l.user_id HAVING SUM(l.points)>?)`,
				weekStart, today, myPoints).Scan(&ahead)
			myRank = ahead + 1
		}
	}
	return map[string]any{"entries": entries, "myRank": myRank, "myPoints": myPoints}
}

// --- Award actions (all idempotent: a repeat returns the existing
// result with alreadyDone=true and awards nothing new) ---

func (s *Server) funCheckin(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.funGuard(w, r, user, "checkin") {
		return
	}
	now := time.Now()
	today := watToday(now)
	weekStart, _, _ := watWeek(now)
	// Streak length including today decides the bonus.
	days := s.checkinDays(user.ID)
	already := days[today]
	days[today] = true
	current, _ := streaks(days, today)
	points := 10
	if current%7 == 0 {
		points += 20 // every 7th day in a row
	}
	awarded := 0
	if !already {
		tx, err := s.db.Begin()
		if err != nil {
			fail(w, 500, "could not check in")
			return
		}
		defer tx.Rollback()
		ok, err := awardPoints(tx, user.ID, "checkin", today, today, points)
		if err != nil {
			fail(w, 500, "could not check in")
			return
		}
		if err := tx.Commit(); err != nil {
			fail(w, 500, "could not check in")
			return
		}
		if ok {
			awarded = points
		} else {
			already = true
		}
	}
	total, week := s.funTotals(user.ID, weekStart, today)
	writeJSON(w, 200, map[string]any{
		"checkedInToday": true, "alreadyDone": already,
		"pointsEarned": awarded, "streak": current,
		"points": total, "weekPoints": week,
	})
}

func (s *Server) funQuizAnswer(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.funGuard(w, r, user, "quiz") {
		return
	}
	var in struct {
		Choice *int `json:"choice"`
	}
	if readJSON(r, &in) != nil || in.Choice == nil {
		fail(w, 400, "choose an answer")
		return
	}
	now := time.Now()
	today := watToday(now)
	weekStart, _, _ := watWeek(now)
	q := funQuestionForDay(today)
	if *in.Choice < 0 || *in.Choice >= len(q.Options) {
		fail(w, 400, "choose an answer")
		return
	}
	correct := *in.Choice == q.Correct
	points := 2 // participation
	if correct {
		points = 15
	}
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not save your answer")
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO fun_quiz_answers(user_id,day,question_id,choice,correct,points)
		VALUES(?,?,?,?,?,?) ON CONFLICT(user_id,day) DO NOTHING`,
		user.ID, today, q.ID, *in.Choice, boolInt(correct), points)
	if err != nil {
		fail(w, 500, "could not save your answer")
		return
	}
	n, _ := res.RowsAffected()
	already := n == 0
	if !already {
		if _, err := awardPoints(tx, user.ID, "quiz", today, today, points); err != nil {
			fail(w, 500, "could not save your answer")
			return
		}
	}
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not save your answer")
		return
	}
	myChoice, myCorrect, myPoints := *in.Choice, correct, points
	if already {
		_ = s.db.QueryRow(`SELECT choice,correct,points FROM fun_quiz_answers
			WHERE user_id=? AND day=?`, user.ID, today).Scan(&myChoice, &myCorrect, &myPoints)
	}
	total, week := s.funTotals(user.ID, weekStart, today)
	writeJSON(w, 200, map[string]any{
		"answered": true, "alreadyDone": already, "myChoice": myChoice,
		"correct": myCorrect, "correctIndex": q.Correct,
		"pointsEarned": map[bool]int{true: 0, false: myPoints}[already],
		"points":       total, "weekPoints": week,
	})
}

// Daily Bonus Wheel: guaranteed small points, once a day, outcome
// chosen server-side with crypto/rand. No stakes, no losses — it is
// a daily bonus, not a game of chance for money.
var funWheelSegments = []int{5, 10, 15, 20, 25, 30}
var funWheelWeights = []int{35, 30, 20, 10, 4, 1} // percent

func funWheelPick() int {
	total := 0
	for _, wgt := range funWheelWeights {
		total += wgt
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(total)))
	if err != nil {
		return 0
	}
	roll := int(n.Int64())
	for i, wgt := range funWheelWeights {
		if roll < wgt {
			return i
		}
		roll -= wgt
	}
	return 0
}

func (s *Server) funWheelSpin(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.funGuard(w, r, user, "wheel") {
		return
	}
	now := time.Now()
	today := watToday(now)
	weekStart, _, _ := watWeek(now)
	seg := funWheelPick()
	points := funWheelSegments[seg]
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not spin")
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO fun_wheel_spins(user_id,day,segment,points)
		VALUES(?,?,?,?) ON CONFLICT(user_id,day) DO NOTHING`,
		user.ID, today, seg, points)
	if err != nil {
		fail(w, 500, "could not spin")
		return
	}
	n, _ := res.RowsAffected()
	already := n == 0
	if !already {
		if _, err := awardPoints(tx, user.ID, "wheel", today, today, points); err != nil {
			fail(w, 500, "could not spin")
			return
		}
	}
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not spin")
		return
	}
	if already {
		_ = s.db.QueryRow(`SELECT segment,points FROM fun_wheel_spins
			WHERE user_id=? AND day=?`, user.ID, today).Scan(&seg, &points)
	}
	total, week := s.funTotals(user.ID, weekStart, today)
	writeJSON(w, 200, map[string]any{
		"spunToday": true, "alreadyDone": already, "segment": seg,
		"pointsEarned":  map[bool]int{true: 0, false: points}[already],
		"segmentPoints": points, "points": total, "weekPoints": week,
	})
}

func (s *Server) funChallengeClaim(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.funGuard(w, r, user, "challenge") {
		return
	}
	key := r.PathValue("key")
	var def *funChallenge
	for i := range funChallenges {
		if funChallenges[i].Key == key {
			def = &funChallenges[i]
		}
	}
	if def == nil {
		fail(w, 404, "unknown challenge")
		return
	}
	now := time.Now()
	today := watToday(now)
	weekStart, startUTC, endUTC := watWeek(now)
	if s.challengeProgress(user.ID, key, weekStart, startUTC, endUTC) < def.Target {
		fail(w, 409, "challenge not complete yet")
		return
	}
	s.funClaim(w, user, "challenge", fmt.Sprintf("%s:%s", key, weekStart), today, weekStart, def.Points)
}

func (s *Server) funAchievementClaim(w http.ResponseWriter, r *http.Request, user *User) {
	if !s.funGuard(w, r, user, "achievement") {
		return
	}
	key := r.PathValue("key")
	var def *funAchievement
	for i := range funAchievements {
		if funAchievements[i].Key == key {
			def = &funAchievements[i]
		}
	}
	if def == nil {
		fail(w, 404, "unknown achievement")
		return
	}
	now := time.Now()
	today := watToday(now)
	weekStart, _, _ := watWeek(now)
	if !s.achievementDone(user.ID, key, today) {
		fail(w, 409, "achievement not earned yet")
		return
	}
	s.funClaim(w, user, "achievement", key, today, weekStart, def.Points)
}

func (s *Server) funClaim(w http.ResponseWriter, user *User, kind, ref, today, weekStart string, points int) {
	tx, err := s.db.Begin()
	if err != nil {
		fail(w, 500, "could not claim")
		return
	}
	defer tx.Rollback()
	ok, err := awardPoints(tx, user.ID, kind, ref, today, points)
	if err != nil {
		fail(w, 500, "could not claim")
		return
	}
	if err := tx.Commit(); err != nil {
		fail(w, 500, "could not claim")
		return
	}
	total, week := s.funTotals(user.ID, weekStart, today)
	earned := 0
	if ok {
		earned = points
	}
	writeJSON(w, 200, map[string]any{
		"claimed": true, "alreadyDone": !ok, "pointsEarned": earned,
		"points": total, "weekPoints": week,
	})
}
