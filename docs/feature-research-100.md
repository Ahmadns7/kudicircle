# KudiCircle — Competitor Research & 100-Feature Upgrade

Research (14 Dec 2026): Upwork, Fiverr, Freelancer.com, PeoplePerHour, Contra,
Toptal, Facebook, LinkedIn, X, Terawork, Asuqu (closed, historical), Jobberman,
OPay, PalmPay, Chipper Cash, plus OWASP/NIST/WCAG 2.2 guidance.

Key findings:
- No competitor combines social + freelancing marketplace + wallet/escrow;
  that combination is KudiCircle's differentiation (Contra closest on social).
- Industry-standard expectations: structured profiles w/ completeness, faceted
  search, screening questions, proposal comparison, revision flow, tips,
  endorsements/recommendations, availability + response-time signals.
- Trust is the product in Nigeria: visible escrow states, fee transparency
  before confirm, anti-scam warnings at moment of risk, report/block/mute,
  moderation queue with appeals, tiered verification UX (test-mode labelled,
  no CBN/NDIC claims).
- Security baseline: TOTP 2FA + recovery codes, step-up auth, security
  activity log, login alerts, data export, account deactivation, privacy
  controls, panic freeze.
- Low-bandwidth/mobile-first: data-saver, offline drafts, PWA, dark mode,
  text scaling, reduced motion, keyboard/a11y.

Already implemented before this upgrade (not counted): social feed/groups/
stories/events/marketplace, services/jobs/contracts/milestones/hourly/
contests/invites/alerts/badges/levels/analytics/custom offers, wallet/
escrow/disputes/featured, ratings/recommended, auth hardening/CAPTCHA,
landing/demo/PWA/backups, admin analytics, push, referrals.

## The 100 features (status updated as batches land)

### A. Account security & trust/safety (1–20)
1. TOTP 2FA setup/verify/disable — ✅
2. Recovery codes (hashed, single-use) — ✅
3. Security activity log / login history — ✅
4. Change password with step-up — ✅
5. Change email with confirmation — ✅
6. Account deactivation + reactivation — ✅
7. Data export (JSON) — ✅
8. Privacy settings (visibility/discoverable/message policy) — ✅
9. Block users (enforced) — ✅
10. Mute users — ✅
11. Report user/post/message/service/job — ✅
12. My reports + status (support inbox) — ✅
13. Admin moderation queue — ✅
14. Admin report actions (dismiss/warn/remove) — ✅
15. Common-password blocklist check — ✅
16. Session device labels — ✅
17. Login-alert preferences — ✅
18. Panic freeze (revoke sessions + freeze wallet) — ✅
19. Reserved/similar username guard — ✅
20. Security checkup score — ✅

### B. Profiles & discovery (21–40)
21. Profile completeness score + checklist — ✅
22. Availability status + next-available date — ✅
23. Languages on profile — ✅
24. Timezone + local-time display — ✅
25. Response-time stats — ✅
26. Repeat-client rate — ✅
27. Skill endorsements — ✅
28. Recommendations (request/write/hide) — ✅
29. Featured portfolio pins — ✅
30. Profile view counts — ✅
31. Who-viewed-me (privacy-aware) — ✅
32. People you may know — ✅
33. Trending skills — ✅
34. Category browse tree — ✅
35. Unified faceted search API — ✅
36. Recent searches — ✅
37. Search suggestions/autocomplete — ✅
38. Compare freelancers side-by-side — ✅
39. Saved collections/folders — ✅
40. Shareable profile card (copy link + summary) — ✅

### C. Jobs, contracts & messaging (41–60)
41. Screening questions on jobs — ✅
42. Proposal templates — ✅
43. Proposal comparison view — ✅
44. Edit/withdraw proposal — ✅
45. Job close/reopen/expire — ✅
46. Duplicate job — ✅
47. Contract activity timeline — ✅
48. Revision request flow — ✅
49. Auto-approval countdown info — ✅
50. Tips/bonuses via ledger — ✅
51. Private contract notes — ✅
52. Delivery file version list — ✅
53. Message reactions — ✅
54. Message edit/delete — ✅
55. Typing indicator — ✅
56. Read receipts with privacy toggle — ✅
57. Pinned messages — ✅
58. Message search — ✅
59. Quick/canned replies — ✅
60. Interview scheduling proposals — ✅

### D. Social, wallet UX & trust (61–80)
61. Hashtags + trending tags — ✅
62. Bookmark collections — ✅
63. Pinned post on profile — ✅
64. Quote share — ✅
65. Post drafts — ✅
66. Scheduled posts — ✅
67. Group rules + pinned post — ✅
68. Group moderators/roles — ✅
69. Event reminders — ✅
70. Comment reactions — ✅
71. Comment edit/delete — ✅
72. Wallet transaction search/filter + CSV export — ✅
73. Monthly wallet statement summary — ✅
74. Escrow state explainer timeline — ✅
75. Fee calculator — ✅
76. Savings goals (test-mode tracking) — ✅
77. Payment request links (test-mode) — ✅
78. Invoice generator (print view) — ✅
79. Trust score breakdown — ✅
80. Scam-pattern detector warnings — ✅

### E. Notifications, admin, design/a11y/perf (81–100)
81. Notification preference center — ✅
82. Quiet hours — ✅
83. Notification grouping — ✅
84. Single mark-read + archive — ✅
85. Digest preview — ✅
86. Admin user search/manage — ✅
87. Admin audit log — ✅
88. Admin announcement banner — ✅
89. Maintenance mode toggle — ✅
90. Feature flags — ✅
91. Feedback/bug report — ✅
92. Help center FAQ — ✅
93. Community rules page — ✅
94. Public transparency stats — ✅
95. Theme toggle (light/dark/system) + design tokens — ✅
96. Text-size + reduced-motion settings — ✅
97. Data-saver mode — ✅
98. Keyboard shortcuts help — ✅
99. Skip link / focus / ARIA polish — ✅
100. Offline draft queue + online indicator — ✅

## Implementation status (14 Dec 2026)
All 100 implemented across security2.go, discovery.go, work2.go, social2.go,
platform.go (+ matching React hubs under Discover/Work/Social/Security/
Settings). Login enforces TOTP/recovery codes + deactivation; notification
prefs gate in-app notifications; maintenance mode blocks non-admin
mutations. Caveats: payment-request pay + savings goals are test-mode
simulations (no ledger movement, direct transfers remain forbidden);
auto-approval is countdown info only (escrow never auto-releases);
scheduled posts publish on poll; digest is an in-app preview (no SMTP yet);
block/mute/privacy enforcement is in the new endpoints + severing ties —
feed/search exclusion of blocked/muted authors is a follow-up.
