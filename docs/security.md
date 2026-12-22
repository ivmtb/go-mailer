# Security

GoMailer can send mail as your domains, so a leaked key or an open endpoint is a spam risk and a reputation risk. These are the layers that limit the damage.

## API keys

- Format: `gm_` plus 40 random characters (about 238 bits of entropy).
- Stored only as **SHA-256 hashes**. The full key is shown once, at creation.
- A key can be **paused** (rejected immediately, settings kept) or deleted.
- The same key works for the HTTP API (`Authorization: Bearer` or `X-API-Key`) and SMTP (password, with username `gomail`), if both are enabled for it.

### Per-key restrictions

| Restriction | Format | Empty means |
|---|---|---|
| Sender domains | `example.com` | all configured domains |
| Recipients | `user@example.com` or `@example.com` | anyone (server keys) |
| Websites (origins) | `https://acme.com`, `acme.com`, `*.acme.com` | no browser requests allowed |
| Client IPs | `203.0.113.7`, `203.0.113.0/24`, IPv6 too | any IP |
| Rate limits | per minute / per hour | global defaults |
| Channels | HTTP API, SMTP | n/a (at least one is required) |

**Website form keys** must have both websites and recipients, and can't use SMTP. If one leaks, it can only send to your own inbox from your own site.

**Server keys** refuse any request that carries an `Origin` or `Referer` header, so a server key pasted into a web page by mistake stops working instead of becoming an open relay.

## Rate limits

| Limit | Default | Purpose |
|---|---|---|
| Per key, per minute / hour | 30 / 500 | Caps the damage from a leaked key or a runaway job |
| Per client IP, per minute | 30 | Slows brute force and abuse from one source |
| Per recipient, per hour | 20 | Stops "reset my password" flooding of a third party's inbox. Not applied to keys locked to fixed recipients (your own inbox) |

Rate limits are kept in memory (fixed windows) and reset when the container restarts.

## IP blocking and auto-ban

- **Manual blocks:** single IPs or CIDR ranges, on the Security page. Blocked clients are refused on the API, SMTP and the admin login.
- **Auto-ban:** `AUTH_FAIL_BAN_COUNT` (10) failed authentications from one IP within 10 minutes, on any channel, bans the IP for `AUTH_FAIL_BAN_MINUTES` (60). Bans are listed on the Security page and can be lifted.

## Client IP detection

Behind Traefik, Nginx or Caddy, GoMailer reads the client IP from `X-Forwarded-For` (`TRUST_PROXY=true`, the default). If Cloudflare proxies the domain, set `REAL_IP_HEADER=CF-Connecting-IP`.

If port 8080 is reachable **without** a proxy, set `TRUST_PROXY=false`. Otherwise clients could fake their IP to get around IP restrictions and bans.

SMTP always uses the real TCP peer address.

## Admin UI

- Credentials only from the environment; nothing in the UI or database can change them.
- Server-side sessions with `HttpOnly`, `SameSite=Lax` cookies (`Secure` when `BASE_URL` is `https`).
- CSRF token on every form.
- Failed logins count towards the auto-ban.
- Strict Content-Security-Policy (no inline scripts or styles), `X-Frame-Options: DENY`, `nosniff`, and `Referrer-Policy: same-origin`.

Use a long random `ADMIN_PASSWORD`. If you want to, add another layer in front of `/admin` at the proxy (IP allow list, basic auth, or your platform's forward-auth). The API at `/api/` doesn't need it.

## SMTP

- `AUTH` is only offered after TLS (STARTTLS on 587, implicit TLS on 465) unless `SMTP_ALLOW_INSECURE_AUTH=true`.
- Every command after `AUTH` is checked against the key's rules: sender domain at `MAIL FROM`, recipients at `RCPT TO`, rate limits and message size at `DATA`.
- No relaying without authentication; port 25 (inbound MX) isn't opened at all.

## Message handling

- `Bcc:` headers are stripped; existing `DKIM-Signature` and `Return-Path` headers are removed and replaced.
- Only a safe list of custom headers is accepted through the API.
- Every message is DKIM-signed with the domain's own 2048-bit RSA key.

## Privacy and retention

- `KEEP_BODIES=false` (default): message bodies are deleted as soon as delivery finishes, so password-reset and login links aren't stored. Headers and delivery logs are kept.
- `RETENTION_DAYS=30`: messages, logs and events older than this are deleted hourly. Expired bans are cleaned up too.
- The database (`/data/mailer.db`) holds DKIM private keys. Protect and back up the volume accordingly.

## Checklist for production

- [ ] Long random `ADMIN_PASSWORD`
- [ ] HTTPS on the admin/API domain
- [ ] `TRUST_PROXY` set correctly for your setup
- [ ] One key per app or site; website forms use **Website form** keys
- [ ] Recipient restrictions on keys that only ever email you
- [ ] SPF, DKIM and DMARC published for every sending domain
- [ ] Volume backups
