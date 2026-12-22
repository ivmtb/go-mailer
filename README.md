# GoMailer

A small self-hosted **transactional email** service written in Go: contact-form submissions, password resets, login links, notifications. It's not built for marketing or bulk mail.

One binary, one container, one SQLite file. No Postfix, no OpenDKIM, no Redis.

![GoMailer dashboard](docs/images/dashboard.png)

**Documentation:** [docs/](docs/README.md): [features](docs/features.md) · [getting started](docs/getting-started.md) · [deployment](docs/deployment.md) · [configuration](docs/configuration.md) · [sending email](docs/sending-email.md) · [admin UI](docs/admin-ui.md) · [security](docs/security.md) · [troubleshooting](docs/troubleshooting.md)

- **SMTP submission**: port 587 (STARTTLS) and 465 (TLS). Username `gomail`, password = API key
- **HTTP API**: `POST /api/v1/send` with a Bearer API key, CORS support for browser forms
- **DKIM signing** with a separate key per domain, generated in the UI with ready-to-paste DNS records and a live DNS check
- **Sender domain allow list**: mail is only accepted from domains you add
- **API keys** scoped per key: sender domains, allowed recipients, allowed websites (origins), allowed client IPs, rate limits, API and/or SMTP access
- **Rate limiting** per key, per client IP and per recipient address
- **IP block list** with automatic bans after repeated failed logins
- **Queue with retries**: backoff 1m → 5m → 15m → 1h → 4h → 8h → 12h → 24h, permanent errors fail at once
- **Suppression list**, filled automatically when a mailbox doesn't exist
- **Logs** in the admin UI: per-recipient status, delivery timeline, SMTP responses, rejected submissions, security events
- **Delivery modes**: `direct` (straight to MX), `relay` (SES/Postmark/Mailgun/…), or `direct_fallback_relay`
- **Admin UI** with a dashboard, a built-in **setup guide** (DNS, API, SMTP, website forms filled in with your settings), domains, API keys, mail log and security. The login comes from `.env` only and cannot be changed from the UI

```
 websites / apps ──HTTP API──┐
                             ├─► GoMailer ──► policy ─► DKIM sign ─► SQLite queue ─► worker ─► recipient MX (port 25)
 apps (SMTP 587/465) ────────┘     (Traefik routes the UI/API;                                  └─► or upstream relay
                                    SMTP ports are published directly)
```

## Run it locally (with Mailpit)

`docker-compose.dev.yml` starts GoMailer together with [Mailpit](https://mailpit.axllent.org), which catches every email so nothing is really sent. You only need Docker.

```bash
docker compose -f docker-compose.dev.yml up --build -d
```

| What | Where |
|---|---|
| Admin UI | http://localhost:8080/admin: `admin` / `dev-password-123` |
| Mailpit (caught emails) | http://localhost:8025 |
| SMTP | `localhost:587` (STARTTLS) and `localhost:465` (TLS); self-signed certificate, so disable verification in your client |

**Automated smoke test.** It logs in, adds the domain `example.test`, creates keys, sends through the API and SMTP, checks that the rules refuse what they should, and confirms the mail reached Mailpit with a DKIM signature:

```bash
docker compose -f docker-compose.dev.yml run --rm smoke
```

**Manual test:**

1. In the admin UI add the domain `example.test`. DNS checks will fail locally; that's expected.
2. Create an API key and copy it.
3. Send a message, then open Mailpit to see it:
   ```bash
   curl -X POST http://localhost:8080/api/v1/send \
     -H "Authorization: Bearer gm_YOUR_KEY" -H "Content-Type: application/json" \
     -d '{"from":"App <no-reply@example.test>","to":"you@example.org","subject":"Hello","text":"It works"}'
   ```
   Or point any app's SMTP settings at `localhost:587` with user `gomail` and the key as the password.
4. Check **Logs** and **Events** in the admin UI.

Useful commands:

```bash
docker compose -f docker-compose.dev.yml logs -f go-mailer   # follow logs
docker compose -f docker-compose.dev.yml up --build -d       # rebuild after code changes
docker compose -f docker-compose.dev.yml down                # stop (keeps data)
docker compose -f docker-compose.dev.yml down -v             # stop and wipe data
```

## Deploying on Dokploy or Coolify

1. **DNS:** create an `A` record `mail.example.com → <server IP>`.
2. Create a **Docker Compose** service from this repository (`docker-compose.yml`).
3. Set environment variables (see [`.env.example`](.env.example)). The minimum is:
   ```env
   ADMIN_PASSWORD=<long random string>
   MAIL_HOSTNAME=mail.example.com
   DELIVERY_MODE=direct            # or relay / direct_fallback_relay
   ```
4. Assign the domain `mail.example.com` to the `go-mailer` service on **port 8080** with HTTPS/Let's Encrypt. The admin UI is then at `https://mail.example.com/admin`.
5. **Open ports 587 and 465** in the server firewall. They are published directly, not through Traefik.
6. **SMTP certificate (recommended):** uncomment the `acme.json` volume for your platform, `TRAEFIK_ACME_FILE` and `user: "0:0"` in `docker-compose.yml`. GoMailer then reuses the certificate Traefik got for `mail.example.com` and reloads it when Traefik renews it. Without this, a self-signed certificate is used and SMTP clients have to skip certificate verification.
7. Log in, add your sending domain(s), publish the DNS records shown, and create API keys.

### Direct delivery checklist (`DELIVERY_MODE=direct`)

Sending straight to Gmail, Outlook and others only works well if all of these are in place. The dashboard checks most of them.

| Item | How |
|---|---|
| Outbound port 25 open | Many VPS providers (Hetzner, DigitalOcean, AWS, Vultr…) block it by default; ask support to unblock it. Use **Test outbound port 25** on the dashboard. |
| Reverse DNS (PTR) | Set the server IP's PTR to `mail.example.com` in your hosting panel. |
| SPF | `v=spf1 a:mail.example.com ~all` on each sending domain (merge into an existing SPF record). |
| DKIM | Shown per domain in the UI: `gmYYYYMM._domainkey.example.com TXT "v=DKIM1; k=rsa; p=…"`. |
| DMARC | `_dmarc.example.com TXT "v=DMARC1; p=quarantine; adkim=r; aspf=r"` |

Check the result with the **Send a test email** form on the dashboard and a [mail-tester.com](https://www.mail-tester.com) address.

If port 25 can't be opened, use `DELIVERY_MODE=relay` with any SMTP provider. You keep the API keys, policies, logs and UI. `direct_fallback_relay` tries direct delivery first and uses the relay only when no MX server can be reached.

## Sending email

### HTTP API

```bash
curl -X POST https://mail.example.com/api/v1/send \
  -H "Authorization: Bearer gm_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx" \
  -H "Content-Type: application/json" \
  -d '{
    "from": "Acme <no-reply@example.com>",
    "to": "user@example.org",
    "subject": "Your login link",
    "text": "Log in: https://app.example.com/magic/abc",
    "html": "<p><a href=\"https://app.example.com/magic/abc\">Log in</a></p>"
  }'
```

| Field | Type | Notes |
|---|---|---|
| `from` | string | Required. `"Name <addr>"` or `addr`. The domain must be configured and allowed for the key. |
| `to`, `cc`, `bcc` | string or array | At least one recipient in total. |
| `reply_to` | string or array | For example, the visitor's address in a contact form. |
| `subject` | string | Required. |
| `text`, `html` | string | At least one is required. Both → `multipart/alternative`. |
| `headers` | object | Only `X-*`, `In-Reply-To`, `References`, `List-Unsubscribe(-Post)`, `List-Id`, `Auto-Submitted`, `Precedence`. |
| `attachments` | array | `[{ "filename": "a.pdf", "content": "<base64>", "content_type": "application/pdf" }]` |

The key can also be sent as an `X-API-Key` header.

Responses:

| Status | Meaning |
|---|---|
| `202` | `{"status":"queued","id":12,"message_id":"…","queued":["user@example.org"],"suppressed":[]}` |
| `401` | missing or invalid API key |
| `403` | blocked by policy: domain, recipient, origin, IP, or banned client |
| `422` | invalid request (missing fields, bad address) |
| `429` | rate limited (`Retry-After: 60`) |

### SMTP

| Setting | Value |
|---|---|
| Host | `mail.example.com` |
| Port | `587` (STARTTLS) or `465` (SSL/TLS) |
| Username | `gomail` |
| Password | an API key |

This works with WordPress SMTP plugins, Laravel/Symfony mailers, Nodemailer, Django and anything else that speaks SMTP. The envelope sender and the `From:` header must both be on an allowed domain. `Bcc:` headers are removed before sending.

### Contact forms straight from the browser

Anything in frontend code is public, so a browser key has to be locked down. Create a dedicated key with:

- **Allowed websites:** `https://acme.com`. Requests from other origins are refused, and keys without origins refuse all browser requests.
- **Allowed recipients:** `info@acme.com`. If the key leaks, it can still only send mail to you.

```js
await fetch("https://mail.example.com/api/v1/send", {
  method: "POST",
  headers: { "Authorization": "Bearer gm_…", "Content-Type": "application/json" },
  body: JSON.stringify({
    from: "Website <form@acme.com>",
    to: "info@acme.com",
    reply_to: form.email.value,
    subject: "New contact form message",
    text: `${form.name.value} wrote:\n\n${form.message.value}`,
  }),
});
```

If the form posts to your own backend first, use a server-side key (no origins) from there. That's better, because the key never reaches the browser.

## Security model

- **API keys** are 43-character random strings (`gm_…`), stored only as SHA-256 hashes and shown once.
- **Per-key restrictions:** sender domains, recipients (`user@x` or `@domain`), browser origins (`https://x`, `x`, `*.x`), client IPs/CIDRs, API/SMTP access, and per-minute/per-hour limits.
- **Global limits:** per client IP and per recipient per hour. The per-recipient limit protects third-party inboxes from password-reset flooding; it is not applied to keys locked to fixed recipients.
- **Auto-ban:** `AUTH_FAIL_BAN_COUNT` failed logins (API, SMTP or admin) within 10 minutes blocks the IP for `AUTH_FAIL_BAN_MINUTES`. Bans show up, and can be lifted, under Security.
- **Admin UI:** credentials come from env only; sessions are server-side, with HttpOnly SameSite cookies, CSRF tokens on every form, login throttling, and a strict CSP.
- **Privacy:** message bodies are deleted once delivery finishes (`KEEP_BODIES=false`), so reset and login links aren't kept. Metadata and logs are purged after `RETENTION_DAYS`.
- **Client IPs:** taken from Traefik's `X-Forwarded-For` (`TRUST_PROXY=true`). If Cloudflare proxies the domain, set `REAL_IP_HEADER=CF-Connecting-IP`.

## Configuration

All settings are environment variables and are documented in [`.env.example`](.env.example).

## Development

```bash
go test ./...
go run ./cmd/go-mailer           # needs ADMIN_PASSWORD, MAIL_HOSTNAME, DATA_DIR=./data
docker build -t go-mailer .
```

Layout:

```
cmd/go-mailer/        entrypoint, healthcheck subcommand
internal/config/      env configuration
internal/store/       SQLite schema and queries
internal/mailer/      policy, MIME building, DKIM, queue worker, direct/relay delivery
internal/smtpd/       SMTP submission server (go-smtp)
internal/security/    rate limiter, IP block list, auto-ban
internal/tlsconf/     SMTP certificate (Traefik acme.json / file / self-signed)
internal/web/         HTTP API + admin UI (html/template, embedded assets)
```

Not included, by design: inbound mail, bounce processing for bounces that arrive later (immediate rejections are handled), open/click tracking, templates, and marketing features.
