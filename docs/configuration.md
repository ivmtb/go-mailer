# Configuration

GoMailer is configured entirely with environment variables. Everything else (domains, API keys, blocks) is managed in the admin UI and stored in the database.

> **Note for `docker-compose.yml` users:** the compose file passes through a selection of variables. To set one that isn't listed under `environment:` (for example `AUTH_FAIL_BAN_COUNT` or `MAX_ATTEMPTS`), add it there.

## Required

| Variable | Default | Description |
|---|---|---|
| `ADMIN_PASSWORD` | none | Admin UI password, at least 12 characters. Use a long random string. It can only be changed here. |
| `MAIL_HOSTNAME` | none | Public hostname of the server, such as `mail.example.com`. Used for the SMTP banner and EHLO, `Message-ID`s, the TLS certificate and DNS checks. |

## Admin and HTTP

| Variable | Default | Description |
|---|---|---|
| `ADMIN_USERNAME` | `admin` | Admin UI username. |
| `BASE_URL` | `https://MAIL_HOSTNAME` | Public URL of the UI and API. Used in snippets and to decide whether cookies are `Secure` (an `https` URL means yes). |
| `HTTP_ADDR` | `:8080` | Listen address for the admin UI and API. |
| `TRUST_PROXY` | `true` | Read the client IP from `X-Forwarded-For`. Keep it on behind Traefik or Nginx; turn it off if port 8080 is reachable directly. |
| `REAL_IP_HEADER` | empty | Read the client IP from this header instead, such as `CF-Connecting-IP` behind Cloudflare. |

## SMTP submission

| Variable | Default | Description |
|---|---|---|
| `SMTP_ADDR` | `:587` | STARTTLS submission listener. |
| `SMTPS_ADDR` | `:465` | Implicit-TLS submission listener. |
| `SMTP_USERNAME` | `gomail` | The SMTP login username. The password is always an API key. |
| `SMTP_ALLOW_INSECURE_AUTH` | `false` | Allow `AUTH` before STARTTLS. Only for trusted internal networks, such as the dev stack. |

## SMTP TLS certificate

GoMailer picks the first option that is configured:

| Variable | Description |
|---|---|
| `TLS_CERT_FILE` + `TLS_KEY_FILE` | PEM certificate chain and key, for example from Certbot. Reloaded when the files change. |
| `TRAEFIK_ACME_FILE` | Path to Traefik's `acme.json` (mounted read-only). The certificate for `MAIL_HOSTNAME` is used and reloaded on renewal. The container must run as root (`user: "0:0"`) to read it. |
| *(neither)* | A self-signed certificate is generated. Mail still works, but SMTP clients must turn off certificate verification. |

## Delivery

| Variable | Default | Description |
|---|---|---|
| `DELIVERY_MODE` | `direct` | `direct`, `relay` or `direct_fallback_relay`. See [Deployment](deployment.md#before-you-start). |
| `RELAY_HOST` | empty | Upstream SMTP host. Required for `relay` and `direct_fallback_relay`. |
| `RELAY_PORT` | `587` | Upstream SMTP port. |
| `RELAY_USERNAME` | empty | Upstream login (leave empty for no auth). |
| `RELAY_PASSWORD` | empty | Upstream password. |
| `RELAY_TLS` | `starttls` | `starttls`, `tls` (implicit, usually port 465) or `none`. |
| `WORKERS` | `4` | Number of parallel delivery workers. |
| `MAX_ATTEMPTS` | `8` | Delivery attempts before a deferred message is marked failed. |

Retry schedule after a temporary failure: 1 min, 5 min, 15 min, 1 h, 4 h, 8 h, 12 h, then every 24 h.

## Limits

| Variable | Default | Description |
|---|---|---|
| `RATE_LIMIT_KEY_PER_MINUTE` | `30` | Messages per API key per minute. Can be overridden per key. |
| `RATE_LIMIT_KEY_PER_HOUR` | `500` | Messages per API key per hour. Can be overridden per key. |
| `RATE_LIMIT_IP_PER_MINUTE` | `30` | Requests per client IP per minute. |
| `RATE_LIMIT_RECIPIENT_PER_HOUR` | `20` | Messages to the same address per hour. Protects inboxes from reset-link flooding. Not applied to keys locked to fixed recipients. |
| `MAX_MESSAGE_MB` | `10` | Largest accepted message (API body or SMTP `DATA`). |
| `MAX_RECIPIENTS` | `50` | Most recipients per message (to + cc + bcc). |

## Security

| Variable | Default | Description |
|---|---|---|
| `AUTH_FAIL_BAN_COUNT` | `10` | Failed logins (API, SMTP or admin) from one IP within 10 minutes before it's banned. |
| `AUTH_FAIL_BAN_MINUTES` | `60` | How long an automatic ban lasts. |

## Storage and logs

| Variable | Default | Description |
|---|---|---|
| `DATA_DIR` | `/data` | Where `mailer.db` lives. |
| `RETENTION_DAYS` | `30` | Messages, logs and events older than this are deleted (checked hourly). |
| `KEEP_BODIES` | `false` | Keep message bodies after delivery so they can be viewed in the UI. Off by default because reset and login links shouldn't be stored. |
| `LOG_LEVEL` | `info` | Set to `debug` for verbose container logs; anything else means `info`. |
| `TZ` | `UTC` | Container time zone. |

## Example: production `.env`

```env
ADMIN_PASSWORD=Zq8…long…random
MAIL_HOSTNAME=mail.example.com
DELIVERY_MODE=direct_fallback_relay
RELAY_HOST=email-smtp.eu-west-1.amazonaws.com
RELAY_PORT=587
RELAY_USERNAME=AKIA…
RELAY_PASSWORD=…
RELAY_TLS=starttls
```

See [`.env.example`](../.env.example) for a commented template.
