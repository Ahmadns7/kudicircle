package app

import (
	"testing"
	"time"
)

func funInsertCheckin(t *testing.T, s *Server, userID int64, day string, points int) {
	t.Helper()
	if _, err := s.db.Exec(`INSERT INTO kudi_points_ledger(user_id,kind,ref,points,day)
		VALUES(?,'checkin',?,?,?)`, userID, day, points, day); err != nil {
		t.Fatal(err)
	}
}

func TestFunAuthRequired(t *testing.T) {
	_, ts := newTestServer(t)
	anon := &testClient{t: t, server: ts}
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/fun"},
		{"POST", "/api/fun/checkin"},
		{"POST", "/api/fun/quiz/answer"},
		{"POST", "/api/fun/wheel/spin"},
		{"POST", "/api/fun/challenges/post_week/claim"},
		{"POST", "/api/fun/achievements/first_post/claim"},
	} {
		if st, _ := anon.do(tc.method, tc.path, map[string]any{"choice": 0}, ""); st != 401 {
			t.Fatalf("%s %s unauthenticated = %d, want 401", tc.method, tc.path, st)
		}
	}
}

func TestFunCheckinStreakIdempotent(t *testing.T) {
	s, ts := newTestServer(t)
	me := signup(t, ts, "fun.streak@gmail.com", "Fun Streak")
	today := watToday(time.Now())
	base, _ := time.ParseInLocation("2006-01-02", today, watZone)
	// Yesterday + day before: today's check-in makes a 3-day streak.
	funInsertCheckin(t, s, me.userID, base.AddDate(0, 0, -1).Format("2006-01-02"), 10)
	funInsertCheckin(t, s, me.userID, base.AddDate(0, 0, -2).Format("2006-01-02"), 10)

	st, body := me.do("POST", "/api/fun/checkin", nil, "")
	if st != 200 || body["alreadyDone"] != false || body["streak"] != float64(3) ||
		body["pointsEarned"] != float64(10) || body["points"] != float64(30) {
		t.Fatalf("checkin = %d %v", st, body)
	}
	// Repeat: idempotent, no new points.
	st, body = me.do("POST", "/api/fun/checkin", nil, "")
	if st != 200 || body["alreadyDone"] != true || body["pointsEarned"] != float64(0) ||
		body["points"] != float64(30) || body["streak"] != float64(3) {
		t.Fatalf("repeat checkin = %d %v", st, body)
	}
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM kudi_points_ledger
		WHERE user_id=? AND kind='checkin' AND day=?`, me.userID, today).Scan(&n)
	if n != 1 {
		t.Fatalf("checkin ledger rows today = %d, want 1", n)
	}
	// Hub reflects it.
	st, body = me.do("GET", "/api/fun", nil, "")
	if st != 200 || body["checkedInToday"] != true || body["streak"] != float64(3) {
		t.Fatalf("hub = %d %v", st, body)
	}
}

func TestFunCheckinSeventhDayBonus(t *testing.T) {
	s, ts := newTestServer(t)
	me := signup(t, ts, "fun.seven@gmail.com", "Fun Seven")
	base, _ := time.ParseInLocation("2006-01-02", watToday(time.Now()), watZone)
	for i := 1; i <= 6; i++ {
		funInsertCheckin(t, s, me.userID, base.AddDate(0, 0, -i).Format("2006-01-02"), 10)
	}
	st, body := me.do("POST", "/api/fun/checkin", nil, "")
	if st != 200 || body["streak"] != float64(7) || body["pointsEarned"] != float64(30) {
		t.Fatalf("7th day checkin = %d %v, want streak 7 +30", st, body)
	}
	// streak_7 achievement now claimable exactly once.
	st, body = me.do("POST", "/api/fun/achievements/streak_7/claim", nil, "")
	if st != 200 || body["pointsEarned"] != float64(50) {
		t.Fatalf("streak_7 claim = %d %v", st, body)
	}
	st, body = me.do("POST", "/api/fun/achievements/streak_7/claim", nil, "")
	if st != 200 || body["alreadyDone"] != true || body["pointsEarned"] != float64(0) {
		t.Fatalf("streak_7 re-claim = %d %v", st, body)
	}
}

func TestFunQuizOncePerDay(t *testing.T) {
	s, ts := newTestServer(t)
	me := signup(t, ts, "fun.quiz@gmail.com", "Fun Quiz")
	today := watToday(time.Now())
	q := funQuestionForDay(today)

	// Hub must not leak the answer before answering.
	st, body := me.do("GET", "/api/fun", nil, "")
	quiz := body["quiz"].(map[string]any)
	if st != 200 || quiz["answered"] != false {
		t.Fatalf("hub quiz = %d %v", st, quiz)
	}
	if _, leaked := quiz["correctIndex"]; leaked {
		t.Fatalf("correctIndex leaked before answering: %v", quiz)
	}
	// Invalid choice rejected, does not consume the day.
	if st, _ := me.do("POST", "/api/fun/quiz/answer", map[string]any{"choice": 99}, ""); st != 400 {
		t.Fatalf("invalid choice = %d, want 400", st)
	}
	// Correct answer: +15.
	st, body = me.do("POST", "/api/fun/quiz/answer", map[string]any{"choice": q.Correct}, "")
	if st != 200 || body["correct"] != true || body["pointsEarned"] != float64(15) ||
		body["points"] != float64(15) {
		t.Fatalf("quiz answer = %d %v", st, body)
	}
	// Second answer (different choice) is ignored.
	other := (q.Correct + 1) % len(q.Options)
	st, body = me.do("POST", "/api/fun/quiz/answer", map[string]any{"choice": other}, "")
	if st != 200 || body["alreadyDone"] != true || body["pointsEarned"] != float64(0) ||
		body["myChoice"] != float64(q.Correct) || body["points"] != float64(15) {
		t.Fatalf("quiz re-answer = %d %v", st, body)
	}
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM kudi_points_ledger
		WHERE user_id=? AND kind='quiz'`, me.userID).Scan(&n)
	if n != 1 {
		t.Fatalf("quiz ledger rows = %d, want 1", n)
	}
	// Wrong answer still gets participation points, once.
	wrong := signup(t, ts, "fun.quiz2@gmail.com", "Fun Quiz Two")
	st, body = wrong.do("POST", "/api/fun/quiz/answer", map[string]any{"choice": other}, "")
	if st != 200 || body["correct"] != false || body["pointsEarned"] != float64(2) {
		t.Fatalf("wrong quiz answer = %d %v", st, body)
	}
}

func TestFunWheelOncePerDay(t *testing.T) {
	s, ts := newTestServer(t)
	me := signup(t, ts, "fun.wheel@gmail.com", "Fun Wheel")
	st, body := me.do("POST", "/api/fun/wheel/spin", nil, "")
	seg, segPts := body["segment"], body["segmentPoints"]
	if st != 200 || body["alreadyDone"] != false || body["pointsEarned"] != segPts {
		t.Fatalf("spin = %d %v", st, body)
	}
	valid := false
	for _, p := range funWheelSegments {
		if segPts == float64(p) {
			valid = true
		}
	}
	if !valid || segPts.(float64) <= 0 {
		t.Fatalf("wheel points %v not a guaranteed segment", segPts)
	}
	// Repeat spin: same segment, no new points.
	st, body = me.do("POST", "/api/fun/wheel/spin", nil, "")
	if st != 200 || body["alreadyDone"] != true || body["segment"] != seg ||
		body["pointsEarned"] != float64(0) || body["points"] != segPts {
		t.Fatalf("re-spin = %d %v", st, body)
	}
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM kudi_points_ledger
		WHERE user_id=? AND kind='wheel'`, me.userID).Scan(&n)
	if n != 1 {
		t.Fatalf("wheel ledger rows = %d, want 1", n)
	}
}

func TestFunChallengesAndAchievements(t *testing.T) {
	s, ts := newTestServer(t)
	me := signup(t, ts, "fun.chal@gmail.com", "Fun Chal")
	// Not complete yet -> 409; unknown keys -> 404.
	if st, _ := me.do("POST", "/api/fun/challenges/post_week/claim", nil, ""); st != 409 {
		t.Fatalf("incomplete challenge claim = %d, want 409", st)
	}
	if st, _ := me.do("POST", "/api/fun/challenges/nope/claim", nil, ""); st != 404 {
		t.Fatalf("unknown challenge = %d, want 404", st)
	}
	if st, _ := me.do("POST", "/api/fun/achievements/nope/claim", nil, ""); st != 404 {
		t.Fatalf("unknown achievement = %d, want 404", st)
	}
	if st, _ := me.do("POST", "/api/fun/achievements/first_post/claim", nil, ""); st != 409 {
		t.Fatalf("unearned achievement = %d, want 409", st)
	}
	// Real action: a post now (UTC created_at inside this WAT week).
	if _, err := s.db.Exec(`INSERT INTO posts(author_id,body) VALUES(?,'hello fun')`, me.userID); err != nil {
		t.Fatal(err)
	}
	st, body := me.do("POST", "/api/fun/challenges/post_week/claim", nil, "")
	if st != 200 || body["pointsEarned"] != float64(20) {
		t.Fatalf("post_week claim = %d %v", st, body)
	}
	st, body = me.do("POST", "/api/fun/challenges/post_week/claim", nil, "")
	if st != 200 || body["alreadyDone"] != true || body["pointsEarned"] != float64(0) {
		t.Fatalf("post_week re-claim = %d %v", st, body)
	}
	st, body = me.do("POST", "/api/fun/achievements/first_post/claim", nil, "")
	if st != 200 || body["pointsEarned"] != float64(20) || body["points"] != float64(40) {
		t.Fatalf("first_post claim = %d %v", st, body)
	}
	// Comments on my OWN post must not count toward comments_week.
	var postID int64
	_ = s.db.QueryRow(`SELECT id FROM posts WHERE author_id=?`, me.userID).Scan(&postID)
	for i := 0; i < 3; i++ {
		if _, err := s.db.Exec(`INSERT INTO comments(post_id,author_id,body) VALUES(?,?,'self')`,
			postID, me.userID); err != nil {
			t.Fatal(err)
		}
	}
	if st, _ := me.do("POST", "/api/fun/challenges/comments_week/claim", nil, ""); st != 409 {
		t.Fatalf("self-comment farming claim = %d, want 409", st)
	}
}

func TestFunLeaderboardExclusions(t *testing.T) {
	s, ts := newTestServer(t)
	alice := signup(t, ts, "fun.alice@gmail.com", "Fun Alice")
	bob := signup(t, ts, "fun.bob@gmail.com", "Fun Bob")
	today := watToday(time.Now())
	award := func(userID int64, ref string, pts int) {
		t.Helper()
		if _, err := s.db.Exec(`INSERT INTO kudi_points_ledger(user_id,kind,ref,points,day)
			VALUES(?,'checkin',?,?,?)`, userID, ref, pts, today); err != nil {
			t.Fatal(err)
		}
	}
	award(alice.userID, today, 30)
	award(bob.userID, today, 10)
	// Excluded accounts with huge scores must not appear.
	excluded := map[string]string{
		"fun.testacct@gmail.com": `UPDATE users SET is_test=1 WHERE id=?`,
		"fun.banned@gmail.com":   `UPDATE users SET is_banned=1 WHERE id=?`,
		"fun.demo@gmail.com":     `UPDATE users SET email='demo_x@demo.kudicircle.local',username='demo_x' WHERE id=?`,
		"fun.deact@gmail.com":    `UPDATE users SET deactivated_at=datetime('now') WHERE id=?`,
	}
	for email, upd := range excluded {
		u := signup(t, ts, email, "Excluded")
		award(u.userID, today, 999)
		if _, err := s.db.Exec(upd, u.userID); err != nil {
			t.Fatal(err)
		}
	}
	st, body := bob.do("GET", "/api/fun", nil, "")
	if st != 200 {
		t.Fatalf("hub = %d %v", st, body)
	}
	lb := body["leaderboard"].(map[string]any)
	entries := lb["entries"].([]any)
	if len(entries) != 2 {
		t.Fatalf("leaderboard entries = %v, want only alice+bob", entries)
	}
	first := entries[0].(map[string]any)
	if first["userId"] != float64(alice.userID) || first["points"] != float64(30) {
		t.Fatalf("leaderboard first = %v", first)
	}
	if lb["myRank"] != float64(2) || lb["myPoints"] != float64(10) {
		t.Fatalf("my rank = %v, want rank 2 with 10", lb)
	}
}

func TestFunWeekAndStreakMath(t *testing.T) {
	// Wednesday 2026-12-16 (WAT) -> week starts Monday 2026-12-14.
	wed := time.Date(2026, 12, 16, 2, 0, 0, 0, watZone)
	start, startUTC, endUTC := watWeek(wed)
	if start != "2026-12-14" || startUTC != "2026-12-13 23:00:00" || endUTC != "2026-12-20 23:00:00" {
		t.Fatalf("watWeek = %s %s %s", start, startUTC, endUTC)
	}
	// 23:30 UTC = 00:30 WAT next day.
	if got := watToday(time.Date(2026, 12, 16, 23, 30, 0, 0, time.UTC)); got != "2026-12-17" {
		t.Fatalf("watToday = %s", got)
	}
	days := map[string]bool{"2026-12-10": true, "2026-12-11": true, "2026-12-12": true,
		"2026-12-14": true, "2026-12-15": true}
	cur, best := streaks(days, "2026-12-16") // today pending, yesterday alive
	if cur != 2 || best != 3 {
		t.Fatalf("streaks = %d/%d, want 2/3", cur, best)
	}
	cur, _ = streaks(days, "2026-12-17") // gap: streak broken
	if cur != 0 {
		t.Fatalf("broken streak = %d, want 0", cur)
	}
	// Quiz rotates and is stable within a day.
	if funQuestionForDay("2026-12-16").ID != funQuestionForDay("2026-12-16").ID ||
		funQuestionForDay("2026-12-16").ID == funQuestionForDay("2026-12-17").ID {
		t.Fatal("quiz rotation broken")
	}
}
