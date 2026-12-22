# Features

GoMailer is built for **transactional** email: messages one person triggers and one person receives. Think contact-form submissions, password resets, magic login links, order confirmations and alerts. It is not a newsletter or marketing tool.

## At a glance

| Area | What you get |
|---|---|
| **Sending** | HTTP API (`POST /api/v1/send`) and SMTP submission on ports 587 (STARTTLS) and 465 (implicit TLS) |
| **Authentication** | API keys (`gm_…`). SMTP uses the username `gomail` and an API key as the password |
| **Domains** | Mail is accepted only from domains you add. Each domain gets its own DKIM key |
| **DKIM** | 2048-bit RSA keys generated in the UI, with ready-to-paste DNS records, live DNS checks and key rotation |
| **Delivery** | Straight to recipients' MX servers (`direct`), through an upstream provider (`relay`), or direct with a relay fallback |
| **Queue and retries** | Persistent SQLite queue. Temporary failures retry after 1m, 5m, 15m, 1h, 4h, 8h, 12h and then every 24h, up to `MAX_ATTEMPTS` |
| **Bounces** | Immediate rejections are handled. Permanent `5xx` errors fail at once, and "mailbox doesn't exist" (`5.1.x`) adds the address to the suppression list |
| **API keys** | Two types: **server/app** and **website form**. Each can be limited by sender domain, recipients, websites (origins), client IPs and rate limits, and allowed on the API, SMTP or both |
| **Rate limiting** | Per key (minute and hour), per client IP and per recipient address |
| **Abuse protection** | IP block list (single IPs or CIDR ranges), automatic bans after repeated failed logins, suppression list |
| **Logs** | Per-recipient delivery status, a timeline for each message, the receiving server's SMTP responses, rejected submissions and security events |
| **Admin UI** | Dashboard, domains, API keys, mail log, event log and security pages. The login is set in environment variables only |
| **Privacy** | Message bodies are deleted after delivery by default; everything else is purged after `RETENTION_DAYS` |
| **Hosting** | One container, one volume. Made for Dokploy and Coolify (Traefik), works anywhere Docker runs |
| **TLS for SMTP** | Reuses Traefik's Let's Encrypt certificate, or your own certificate files, or a generated self-signed one |
| **Local testing** | A dev compose stack with [Mailpit](https://mailpit.axllent.org) catching all mail, plus an automated smoke test |

## How mail flows

```
 websites / apps ──HTTP API──┐
                             ├─► GoMailer ──► policy checks ─► DKIM sign ─► SQLite queue ─► worker
 apps (SMTP 587/465) ────────┘                                                              │
                                                       recipient MX servers (port 25)  ◄────┤
                                                       or an upstream SMTP relay       ◄────┘
```

1. A request arrives through the API or SMTP, authenticated with an API key.
2. **Policy checks:** the key is active and allowed on this channel, the client IP is allowed and not blocked, the sender domain is configured and allowed for the key, recipients are allowed and not suppressed, and rate limits aren't exceeded.
3. The message is normalized: `Message-ID` and `Date` are added if missing, `Bcc:` is stripped, and the message is DKIM-signed with the sender domain's key.
4. Each recipient becomes a delivery in the queue, and the API answers `202 Accepted` immediately.
5. Workers deliver it. A temporary failure is retried with backoff; a permanent failure is marked failed. Everything is logged.

## Two kinds of API key

Most confusion with mail APIs comes from mixing up "my server sends this" and "the visitor's browser sends this". GoMailer makes you choose when you create a key:

| | **Server / app** | **Website form** |
|---|---|---|
| Used from | Your backend, a cron job, WordPress, Laravel… | JavaScript in a public web page |
| Recipients | Anyone (optionally restricted) | Only the addresses you list, such as your own inbox |
| Websites | Browser requests are refused | Only the listed websites (`Origin` must match) |
| Channels | HTTP API and/or SMTP | HTTP API only |
| If the key leaks | Can send as your domains, so keep it secret | Can only send to you, from your site |

## Not included, by design

- Marketing features: lists, campaigns, unsubscribe management, templates, open/click tracking
- Receiving mail (no inbound MX)
- Processing bounces that arrive later by email. Immediate rejections during the SMTP session are handled.
- Multi-user admin accounts. There is one admin login, set in the environment.

These keep GoMailer small and easy to understand. If you need them, use a full ESP for those use cases and keep GoMailer for transactional mail.
