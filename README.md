# MercuReal Chat — a modern social-network core

A new, responsive social application built after reviewing `CompleteFacebookClone.zip`, a DCMS-derived PHP/MySQL WAP site. This is an **independent core rebuild**, not a drop-in replacement or a completed migration of every legacy module.

**Stack:** React 19 + TypeScript + Vite 8, Go 1.26 `net/http`, SQLite with WAL and foreign keys.

## What's working

- Signup, sign-in, sign-out, bcrypt password hashes, expiring server-side sessions.
- Editable name, biography and location; profile timelines.
- Public community feed, friends filter, post/author search, cursor pagination.
- Text and photo posts (JPEG, PNG, GIF), owner-only deletion.
- Likes, comments, saved posts and shareable authenticated post links.
- Friend requests, accept/decline, cancellation and removal.
- Public group discovery, join/leave and member-only group posting.
- Private one-to-one messaging, persisted history and manual refresh.
- Friend-request notifications and mark-as-read.
- Responsive desktop/mobile layouts, keyboard-accessible controls, dialog focus management.
- Local sample photographs and bundled fonts; no external requests needed to render the app after installation.

## Important boundaries

**No existing users, passwords, messages or posts were imported.** The original files were inspected but not executed or modified.

This version is suitable for evaluation and continued development, **not unrestricted public launch**. There is no admin/moderation interface, account recovery, email verification, privacy controls, private groups, group creation UI, video processing, stories, realtime chat, E2EE, forums, gifts, blogs, downloads, push/email notifications, or automated legacy importer. See [migration coverage](docs/MIGRATION.md) and [security/launch checklist](docs/SECURITY.md).

Posts, comments and profiles are visible to signed-in community members. Group membership controls who can post, not who can read. Media URLs require a signed-in session but are not per-post access-controlled. Messages are readable through the API only by their sender/recipient; server operators still have access to the database.

## Quick start — Docker

Install Docker with Compose, then:

```sh
cp .env.example .env
# Optional: set DEMO_MODE=true in .env to explore sample content.
docker compose up --build -d
```

Open **http://localhost:8080**. With demo mode off, create your own account. With demo mode on, choose **Explore the demo**; no shared password is needed.

The service binds to localhost by default. Do not expose it publicly without reviewing `docs/SECURITY.md`.

SQLite and uploaded images are persisted in the `circle-data` Docker volume.

```sh
docker compose logs -f
docker compose down       # stops the app; preserves its data
# docker compose down -v # DESTRUCTIVE: also deletes all stored data
```

## Quick start — native

Prerequisites: **Go 1.26+**, **Node.js 24+**, npm, and a C compiler (SQLite's Go driver uses CGO). On Debian/Ubuntu, install a supported Go release, Node.js, and `build-essential`. Native setup was tested on Linux; Docker is the most portable option.

```sh
cd web
npm ci
npm run build
cd ..
go build -trimpath -o circle-server ./cmd/server

# Empty application:
./circle-server

# OR sample community (use a fresh data directory):
DEMO_MODE=true DATA_DIR=./demo-data ./circle-server
```

Open **http://localhost:8080**. `.env` is read automatically by Docker Compose, **not** by the native Go process; export variables yourself.

### Development with hot reload

In one terminal:

```sh
DEMO_MODE=true go run ./cmd/server
```

In another:

```sh
cd web
npm ci
npm run dev
```

Open the Vite URL (normally `http://localhost:5173`). Vite proxies `/api` and `/media` to port 8080. Keep `SECURE_COOKIES=false` for localhost HTTP.

### Configuration

| Variable | Default | Meaning |
|---|---|---|
| `ADDR` | `127.0.0.1:8080` | HTTP listen address |
| `DATA_DIR` | `./data` | Database and media directory |
| `WEB_DIR` | `./web/dist` | Compiled frontend directory |
| `DEMO_MODE` | `false` | Seed sample content on an empty database and enable demo entry |
| `SECURE_COOKIES` | `false` | Set `true` when accessed over HTTPS |
| `PORT` | `8080` | Compose-only host port |

Demo mode seeds only when the database has no users. Each demo entry creates a separate sample profile; its public posts are shared with other signed-in users. Sample people have no usable passwords and do not automatically reply. A demo profile cannot be recovered after signing out; use a registered account for ongoing work.

## Verification

```sh
go test -race ./...
go vet ./...
cd web
npm ci
npm run build
npx playwright install chromium
npm run test:e2e
```

E2E tests start their own API at port 8081 with a temporary database and clean it up afterwards. Do not run another service on that port.

- Backend tests exercise authentication, authorization, message isolation, validation, persistence and pagination.
- Chromium tests exercise real UI flows, uploads, narrow layouts and a home-feed accessibility scan.
- These are targeted tests, not a security audit or comprehensive accessibility certification.
- See [verification notes](docs/VERIFICATION.md) for the final observed results and limitations.

## Why this architecture?

- **Go:** compiled backend, standard-library HTTP routing, bounded request sizes, straightforward deployment. No claim of a measured speedup over the old project is made.
- **React + TypeScript:** reusable typed components, fast development builds, safe text rendering and clear UI/data contracts.
- **SQLite:** low operational cost for a small community or single-server deployment. WAL, indexes and cursor pagination are included. One database connection serializes operations for predictable transactions; this is not a high-scale architecture.
- **No unnecessary services:** no Redis, queue or search cluster to install just to try the app.

For growth, evaluate PostgreSQL, object storage, background jobs, indexed search, distributed rate limiting and websocket delivery based on measured load—not just language choice.

## Project layout

```text
cmd/server/             HTTP server entrypoint and shutdown
internal/app/           handlers, schema, seed data, backend tests
web/src/components/     feed, authentication, views and shared UI
web/src/                application shell, API client, types and styles
web/tests/              Playwright browser tests
web/public/demo/        illustrative sample images
docs/                   migration, security, API, verification and attribution
Dockerfile              multi-stage production build
compose.yaml            local persistent deployment
.github/workflows/      CI checks
```

## Data and backups

The app creates `DATA_DIR/circle.db` and `DATA_DIR/media/`. Keep both together in backups. Use SQLite's backup API or stop the server before copying the database; copying a live WAL database's main file alone can miss recent changes. Test a restore before relying on a backup.

Current schema initialization is idempotent for a new installation; it is **not** a versioned migration framework. Add explicit migrations before changing a deployed schema.

## Attribution

This source is newly written and does not include the original PHP implementation, database contents, credentials or user media. The original project's DCMS license is preserved for reference in `docs/LEGACY_DCMS_LICENSE.txt`; read [attribution](docs/ATTRIBUTION.md) before reusing legacy code or assets. Sample photos and fonts retain their respective licenses. MercuReal Chat is a working project name, not a trademark-clearance assertion, and is not affiliated with Facebook or Meta.
## Rebrand compatibility

The product is now **MercuReal Chat**, previously named Circle. UI branding, logo/favicon, page metadata, new sample onboarding copy and documentation use the new name.

Internal compatibility identifiers (`circle.db`, `circle_session`, `X-Circle-Request`, `circle.local/social`, the `circle-server` binary and `circle-data` volume) are deliberately unchanged so the rebrand does not create an empty database, discard sessions or break deployments. They are implementation identifiers, not product names. Existing user-created content is not renamed. The included `circle.svg` is a compatibility alias containing the new icon.
