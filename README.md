# MercuReal Chat

A modern social-network core built from scratch by Ahmad Nasir Sadiq of
MercuReal Tech Solutions. Original code and UI — Go API + React frontend,
SQLite storage, single binary deployment.

## Implemented features

- Accounts: signup/login/logout, bcrypt passwords, HttpOnly session cookie
- Profiles: name, bio, location, status/mood, avatar upload, online presence
  (active within 5 minutes), profile pages with wall comments (guestbook)
- Feed: posts, photo posts (jpg/png/gif/webp, max 5MB), likes, comments,
  saved/bookmarked posts
- Notes: long-form posts with a title
- Groups: create, list, join/leave, group-only posting and group pages
- Friends: requests, accept, friend status on profiles
- Private messaging between members
- Notifications: friend requests/accepts, likes, comments, messages, pokes,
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
