# Troubleshooting

Start with the admin UI: the **Mail log** shows each recipient's status and the receiving server's last response, and the **Event log** shows rejections and their reasons. Container logs help too:

```bash
docker compose logs -f go-mailer          # set LOG_LEVEL=debug for more detail
```

## Sending

| Symptom | Likely cause | Fix |
|---|---|---|
| `401 invalid or missing API key` | Typo, deleted key, or missing `Bearer ` prefix | Check the header: `Authorization: Bearer gm_…` |
| `403 … not allowed for this API key` / sender domain refused | The `from` domain isn't added, is paused, or isn't in the key's domain list | Add or resume the domain, or edit the key |
| `403 … may only be used from its allowed websites` | A website key called without an `Origin` header (for example from cURL) | Add `-H "Origin: https://yoursite"` when testing, or use a server key |
| `403 requests from origin … are not allowed` | A server key used from a browser, or the site's origin isn't listed on the key | Use a website key with the exact origin, including `https://` and the port if it isn't standard |
| `403 … not allowed from your IP address` | The key has an IP restriction | Edit the key's IP list. Behind a proxy, check `TRUST_PROXY` / `REAL_IP_HEADER` |
| `403 access denied` | The client IP is blocked or auto-banned | Security → Blocked IPs → remove it |
| `429 rate limit exceeded` | Per-key, per-IP or per-recipient limit | Wait a minute, or raise the key's limits |
| `422` | Missing `from`, `subject`, recipients or body, or an invalid address | Read the `error` message |
| Recipient in `suppressed` | The address bounced earlier as non-existent | Security → Suppressions → remove it if it's valid now |

## SMTP clients

| Symptom | Fix |
|---|---|
| Certificate error / "self-signed certificate" | Set up a trusted certificate (`TRAEFIK_ACME_FILE` or `TLS_CERT_FILE`, see [Deployment](deployment.md)), or turn off verification in the client while testing |
| `AUTH` not offered / "must issue STARTTLS first" | Use STARTTLS on 587 or TLS on 465. Most clients call this "TLS" (587) or "SSL" (465) |
| `535 Authentication credentials invalid` | Username must be `gomail` (or your `SMTP_USERNAME`) and the password a key with **SMTP** access enabled |
| Connection timeout on 587/465 | The ports aren't open in the host firewall or cloud security group, or not published in compose |
| `550` sender rejected | The envelope sender or `From:` domain isn't allowed. Some plugins need "Force from email" |

## Delivery

| Mail log shows | Meaning | Fix |
|---|---|---|
| **Retrying**, `dial tcp …:25: i/o timeout` | Outbound port 25 is blocked | Dashboard → Test outbound port 25. Ask your provider to unblock it, or use `DELIVERY_MODE=relay` / `direct_fallback_relay` |
| **Failed**, `550 5.7.1 … PTR` / "reverse DNS" | The server IP has no matching PTR | Set the PTR to `MAIL_HOSTNAME` in your hosting panel |
| **Failed**, `550 5.7.26` / "unauthenticated" (Gmail) | SPF or DKIM is missing or failing | Fix the records on the domain page until they're green |
| **Failed**, `5.7.1 … blocked` / "listed" | The server IP is on a blocklist | Check at MXToolbox and request delisting, or use a relay |
| **Failed**, `550 5.1.1 user unknown` | The address doesn't exist | It's suppressed automatically; nothing to do |
| **Retrying**, `421` / `451` greylisting | The receiver asks to try again later | Normal; it's retried automatically |
| Delivered, but it lands in spam | Reputation or content | Send a test to mail-tester.com, publish DMARC, send both text and HTML, avoid URL shorteners |
| Relay errors (`535`, `530`) | Wrong relay credentials or TLS mode | Check `RELAY_*`, and `RELAY_TLS=tls` for port 465 |

## DNS checks stay red

- Changes can take minutes to hours to show up; **Check again** re-runs the lookups.
- Many DNS panels add the domain automatically: enter `gm202612._domainkey` rather than `gm202612._domainkey.example.com.example.com`.
- Paste the whole DKIM value. Long values are split into multiple strings automatically; that's fine.
- Only one SPF record (`v=spf1 …`) may exist. Merge them.
- If the domain uses Cloudflare, TXT records are never proxied, so that's not the problem. But an A record for `MAIL_HOSTNAME` must be **DNS only** (grey cloud) for SMTP to reach the server.

## Admin UI

| Symptom | Fix |
|---|---|
| Can't log in, no error | Cookies are `Secure` when `BASE_URL` is `https`. Open the UI over HTTPS, or set `BASE_URL` to the URL you actually use |
| "Access denied" on the login page | Your IP was auto-banned after failed logins. Wait `AUTH_FAIL_BAN_MINUTES`, or restart with a higher `AUTH_FAIL_BAN_COUNT` |
| Logged out after a deploy | Sessions are in memory; log in again |
| Forgot the password | Change `ADMIN_PASSWORD` in the environment and redeploy |

## Container won't start

| Log line | Fix |
|---|---|
| `ADMIN_PASSWORD must be set and at least 12 characters long` | Set a longer password |
| `MAIL_HOSTNAME must be set to a fully qualified domain name` | Set it to something like `mail.example.com` |
| `RELAY_HOST is required when DELIVERY_MODE=…` | Set it for `relay` / `direct_fallback_relay` |
| `TLS_CERT_FILE and TLS_KEY_FILE must be set together` | Set both, or neither |
| `permission denied` on `acme.json` | Add `user: "0:0"`; `acme.json` is root-only |
| `no certificate for <host> in Traefik acme.json yet` (warning) | Traefik hasn't got a certificate for `MAIL_HOSTNAME` yet. Assign that domain to the service with HTTPS and wait for issuance. Meanwhile a self-signed certificate is used |
| `bind: address already in use` | Another service on the host uses 587/465 (an existing Postfix, for example) |
