package app

import "testing"

// Regression: admin referral release duplicate-check used non-existent
// trigger_type column, error was ignored, so existing rewards looked
// absent and could be recreated. Column is trigger_kind.
func TestReferralRewardDuplicateCheckQuery(t *testing.T) {
	s, _ := newTestServer(t)
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM referral_rewards WHERE referral_id=? AND trigger_kind='first_contract'`, 999999).Scan(&n); err != nil {
		t.Fatalf("duplicate-check query failed: %v", err)
	}
	if n != 0 {
		t.Fatalf("count=%d want 0", n)
	}
}
