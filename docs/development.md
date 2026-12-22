# Development

## Requirements

- Go 1.26+ (the pure-Go SQLite driver `modernc.org/sqlite` needs it), **or** just Docker.
- No CGO: builds are static (`CGO_ENABLED=0`).

## Run

```bash
# With Docker (recommended): GoMailer + Mailpit
docker compose -f docker-compose.dev.yml up --build -d

# Or natively
ADMIN_PASSWORD=dev MAIL_HOSTNAME=localhost DATA_DIR=./data \
BASE_URL=http://localhost:8080 TRUST_PROXY=false \
DELIVERY_MODE=relay RELAY_HOST=localhost RELAY_PORT=1025 RELAY_TLS=none \
SMTP_ALLOW_INSECURE_AUTH=true SMTP_ADDR=:2587 SMTPS_ADDR=:2465 \
go run ./cmd/go-mailer
```

## Test

```bash
go test ./...                                              # unit tests
docker compose -f docker-compose.dev.yml run --rm smoke    # end-to-end against the dev stack
```

Without a local Go toolchain:

```bash
docker run --rm -v "$PWD:/src" -w /src golang:1.26-alpine \
  sh -c "gofmt -l . && go vet ./... && go test ./..."
```

The unit tests cover DKIM signing and verification, MIME building and `Bcc` stripping, key generation, submission policy and rate limits, origin and IP matching, the limiter, and Traefik `acme.json` loading. The smoke test (`test/smoke.sh`) exercises the API, both SMTP ports, the policy rejections, DKIM signatures in Mailpit, and renders every admin page.

## Code layout

```
cmd/go-mailer/        entrypoint; `go-mailer healthcheck` subcommand for Docker
internal/config/      environment configuration
internal/store/       SQLite schema, migrations and queries (domains, keys, messages, deliveries, events, blocks)
internal/mailer/      submission policy, MIME building, DKIM, queue workers, direct/relay delivery
internal/smtpd/       SMTP submission server (emersion/go-smtp), PLAIN + LOGIN auth
internal/security/    rate limiter, IP block list, auto-ban, IP/CIDR matching
internal/tlsconf/     SMTP certificate: file / Traefik acme.json / self-signed, hot reload
internal/web/         HTTP API and admin UI
  api.go              POST /api/v1/send, CORS
  admin*.go           admin handlers (dashboard, guide, domains, keys, logs, security)
  dns.go              DNS record generation and live checks
  templates/          html/template pages (layout + partials + one file per page)
  static/             style.css, app.js (embedded with go:embed)
test/smoke.sh         end-to-end test script
```

## Design notes

- **One process:** HTTP server, two SMTP listeners, delivery workers and the hourly purge job all run in one binary.
- **SQLite** in WAL mode with a single connection: simple, durable, and plenty for transactional volumes. Don't run a query while another result set is still open.
- **Queue:** each recipient is a row in `deliveries` with `status` and `next_attempt_at`. Workers claim due rows, deliver, and record events. The queue survives restarts.
- **Outbound SMTP** uses the standard library's `net/smtp` with an explicit EHLO hostname and opportunistic STARTTLS (falling back to plaintext only if the TLS handshake fails, as MTAs commonly do).
- **Migrations** are additive and run at startup (`ALTER TABLE … ADD COLUMN`, ignoring "duplicate column" errors).
- **Admin UI:** server-rendered `html/template`, no build step, no frameworks. Pages render into a buffer, so a template error returns a 500 instead of half a page. The CSP forbids inline styles and scripts, so put styles in `style.css` and behavior in `app.js` (tabs, copy buttons, confirmations). The UI works without JavaScript.
- **Charts** are SVG built in Go (`admin_dashboard.go`), with colors checked for color-blind safety in light and dark mode.

## Adding an admin page

1. Write a handler in `internal/web/admin_*.go` that calls `s.render(w, r, "name", data)`.
2. Create `templates/name.html` defining `title` and `content`.
3. Add `"name"` to `pages` in `admin.go`.
4. Register the route in `server.go`, wrapped in `s.auth(...)`.
5. Add a nav link in `layout.html` if needed, and the path to the page list in `test/smoke.sh`.

## Releasing

Build and push the image wherever you like, or let Dokploy/Coolify build from the repository:

```bash
docker build -t ghcr.io/ivmtb/go-mailer:latest .
```
