# MercuReal Chat

A modern social-network core built from scratch by Ahmad Nasir Sadiq of
MercuReal Tech Solutions. Original code and UI — Go API + React frontend,
SQLite storage, single binary deployment.

## Implemented features

- Accounts: signup/login/logout, bcrypt passwords, HttpOnly session cookie
- Profiles: name, bio, location, status/mood, avatar upload, online presence
  (active within 5 minutes), profile pages with wall comments (guestbook)
- Feed: posts, photo posts (jpg/png/gif/webp, max 5MB), reactions
  (like/love/haha/wow/sad/angry), threaded comments with replies,
  shares/reposts with comment, saved/bookmarked posts, post editing,
  audience selector (public/friends/only-me, enforced server-side),
  polls with voting and percentage results, 30-second new-post polling
- Stories: 24-hour photo/text stories with tray, view tracking, author
  view counts, delete own
- Usernames: unique @handle from email prefix, editable, @mentions in
  posts/comments/stories notify the mentioned user
- Follows: follow/unfollow separate from friends, follower/following counts
- Events: create, upcoming list, going/interested RSVPs with counts
- Marketplace: naira listings with photo/category, browse/search/filter,
  mark sold, message the seller
- Memories: on-this-day card (same month/day in past years, archive
  fallback for posts older than 30 days)
- Notes: long-form posts with a title
- Groups: create, list, join/leave, group-only posting and group pages
- Friends: requests, accept, friend status on profiles
- Private messaging between members
- Notifications: friend requests/accepts, likes, reactions, comments and
  replies, shares, follows, mentions, event RSVPs, messages, pokes,
  wall comments, group joins — with unread count
- Pokes
- Search across people and posts
- Shoutbox: public sidebar messages
- Admin: the first account (or the demo account) is admin; admins can delete
  any post and ban/unban users (banned users cannot sign in)
- Demo mode seeding (`DEMO_MODE=true`)

## Run

```bash
cd web && npm install && npm run build && cd ..
go build -o circle-server ./cmd/server
ADDR=127.0.0.1:8080 DATA_DIR=./data WEB_DIR=./web/dist ./circle-server
```

Environment: `ADDR`, `DATA_DIR` (SQLite db + `uploads/`), `WEB_DIR`,
`SECURE_COOKIES=true` behind HTTPS, `DEMO_MODE=true` to seed a demo admin
(`demo@mercureal.chat` / `demo-password`) on an empty database.

Docker: see `Dockerfile` / `compose.yaml`; GitHub Actions publishes
`ghcr.io/ahmadns7/mercureal-chat:main`.

## Contact

Ahmad Nasir Sadiq, MercuReal Tech Solutions — sadiqahmadnasir7@gmail.com ·
WhatsApp https://wa.me/2347083947529 · https://mercurealtechsolutions.gt.tc
