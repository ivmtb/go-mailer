# Deployment

GoMailer runs as one container:

- **Port 8080** (HTTP) serves the admin UI and the API. Put it behind Traefik or another reverse proxy with HTTPS.
- **Ports 587 and 465** (SMTP submission) are published directly on the host. HTTP proxies don't carry SMTP.
- **`/data`** is a volume that holds the SQLite database (`mailer.db`), including DKIM keys.

## Before you start

1. **A hostname for the server**, such as `mail.example.com`, with an `A` record pointing at the server's IP. It's used for the admin UI, the SMTP banner and EHLO, `Message-ID`s and the TLS certificate.
2. **Choose a delivery mode:**
   - `direct`: GoMailer delivers straight to Gmail, Outlook and others. It needs **outbound port 25** and **reverse DNS (PTR)**, and is free and fully under your control. See the [direct delivery checklist](#direct-delivery-checklist).
   - `relay`: GoMailer hands mail to a provider such as Amazon SES, Postmark, Mailgun or Brevo. Use it when port 25 is blocked or you want the provider's IP reputation. You still get API keys, rules, logs and the UI.
   - `direct_fallback_relay`: tries direct delivery and uses the relay only when no MX server can be reached, for example because port 25 is blocked.

## Dokploy

1. **Create a project**, then add a service of type **Compose**.
2. **Source:** this Git repository (or your fork). Compose path: `docker-compose.yml`.
3. **Environment.** Set at least:
   ```env
   ADMIN_PASSWORD=<a long random string>
   MAIL_HOSTNAME=mail.example.com
   DELIVERY_MODE=direct
   ```
   For relay mode, also set `RELAY_HOST`, `RELAY_PORT`, `RELAY_USERNAME`, `RELAY_PASSWORD` and `RELAY_TLS`. See [Configuration](configuration.md).
4. **Domains.** Add `mail.example.com` to the `go-mailer` service, container port **8080**, with HTTPS and Let's Encrypt.
5. **Trusted SMTP certificate (recommended).** In `docker-compose.yml`, uncomment:
   ```yaml
   user: "0:0"
   environment:
     TRAEFIK_ACME_FILE: /traefik/acme.json
   volumes:
     - /etc/dokploy/traefik/dynamic/acme.json:/traefik/acme.json:ro
   ```
   GoMailer then reuses the certificate Traefik obtained for `mail.example.com` and picks up renewals automatically. Root is needed because `acme.json` is readable only by root.
6. **Deploy.**
7. **Open ports 587 and 465** in the server firewall and in your cloud provider's security group.
8. Open `https://mail.example.com/admin` and log in.

## Coolify

1. **New resource → Docker Compose**, from this Git repository (`docker-compose.yml`).
2. Set the same **environment variables** as above.
3. Set the domain of the `go-mailer` service to `https://mail.example.com:8080`. Coolify uses the port after the domain as the container port.
4. **Trusted SMTP certificate (recommended):** same as for Dokploy, but mount Coolify's file:
   ```yaml
   - /data/coolify/proxy/acme.json:/traefik/acme.json:ro
   ```
5. Deploy, open ports 587 and 465, then log in at `https://mail.example.com/admin`.

> The `acme.json` paths are the platforms' defaults. If your installation differs, find the file with `sudo find / -name acme.json 2>/dev/null` on the host.

## Plain Docker / other hosts

```bash
docker build -t go-mailer .
docker run -d --name go-mailer --restart unless-stopped \
  -e ADMIN_PASSWORD='<long random string>' \
  -e MAIL_HOSTNAME=mail.example.com \
  -e DELIVERY_MODE=direct \
  -e TLS_CERT_FILE=/certs/fullchain.pem -e TLS_KEY_FILE=/certs/privkey.pem \
  -v /etc/letsencrypt/live/mail.example.com:/certs:ro \
  -v go-mailer-data:/data \
  -p 127.0.0.1:8080:8080 -p 587:587 -p 465:465 \
  go-mailer
```

Then put Nginx, Caddy or Traefik in front of `127.0.0.1:8080` with HTTPS. Keep `TRUST_PROXY=true` (the default) so client IPs are read from `X-Forwarded-For`. If port 8080 is exposed with no proxy in front, set `TRUST_PROXY=false`.

> With Certbot, the files in `live/` are symlinks into `archive/`. Mount the whole `/etc/letsencrypt` directory if the symlinks don't resolve inside the container. GoMailer reloads the certificate when the file changes.

## After the first login

1. **Domains → add your sending domain** (for example `example.com`, not `mail.example.com`, unless you send from that).
2. Publish the **DKIM, SPF and DMARC** records shown on the domain page, then click **Check again** until all are green.
3. **API keys → New API key**. Create one key per app or website.
4. On the **Dashboard**, work through the setup checklist and use **Send a test email**. Send one to a [mail-tester.com](https://www.mail-tester.com) address to get a spam score.

## DNS records

For each sending domain:

| Record | Name | Value |
|---|---|---|
| DKIM | `gmYYYYMM._domainkey.example.com` | `v=DKIM1; k=rsa; p=…` (copy it from the domain page) |
| SPF, direct mode | `example.com` | `v=spf1 a:mail.example.com ~all` |
| SPF, relay mode | `example.com` | Your provider's include, such as `v=spf1 include:amazonses.com ~all` |
| DMARC | `_dmarc.example.com` | `v=DMARC1; p=quarantine; adkim=r; aspf=r` |

A domain can have only one SPF record. If one already exists (for Google Workspace, say), add the new `a:` or `include:` part to it instead of creating a second record.

For the server itself:

| Record | Name | Value |
|---|---|---|
| A | `mail.example.com` | server IP |
| PTR (reverse DNS) | server IP | `mail.example.com`. Set it in your hosting provider's panel, not at your DNS provider |

## Direct delivery checklist

| Item | Why | How to check |
|---|---|---|
| Outbound port 25 open | Receiving servers listen on 25 | Dashboard → **Test outbound port 25**. Hetzner, DigitalOcean, AWS, Vultr, Linode and others block it on new accounts; ask support to lift it |
| PTR = `MAIL_HOSTNAME` | Gmail and Outlook distrust IPs without matching reverse DNS | Dashboard checklist → **Reverse DNS** |
| SPF includes the server | Authorizes the server for your domain | Domain page |
| DKIM published | Proves mail wasn't altered | Domain page |
| DMARC published | Required by Gmail and Yahoo for bulk senders; helps everyone | Domain page |
| Clean IP | Some IP ranges start out on blocklists | Check the IP at [MXToolbox](https://mxtoolbox.com/blacklists.aspx) |

A new IP has no reputation yet. Start with low volumes; transactional mail usually builds a good reputation quickly.

## Relay providers

Set `DELIVERY_MODE=relay` and fill in the provider's SMTP credentials:

| Provider | `RELAY_HOST` | `RELAY_PORT` | `RELAY_TLS` |
|---|---|---|---|
| Amazon SES | `email-smtp.<region>.amazonaws.com` | 587 | `starttls` |
| Postmark | `smtp.postmarkapp.com` | 587 | `starttls` |
| Mailgun | `smtp.mailgun.org` (EU: `smtp.eu.mailgun.org`) | 587 | `starttls` |
| Brevo | `smtp-relay.brevo.com` | 587 | `starttls` |
| Any SMTPS relay | … | 465 | `tls` |

GoMailer still DKIM-signs mail with your domain's key, so publish the DKIM record from the domain page. Also follow the provider's own domain-verification steps.

## Upgrades

Redeploy from the latest commit. On Dokploy or Coolify, press **Deploy** or **Redeploy**; with plain Docker, rebuild and recreate the container. Database migrations run automatically at startup, and the queue survives restarts.

## Backups

Everything lives in `/data/mailer.db`. Back up the volume, or copy the file while the service is stopped:

```bash
docker compose stop go-mailer
docker run --rm -v go-mailer_go-mailer-data:/data -v "$PWD":/backup alpine \
  cp /data/mailer.db /backup/mailer-$(date +%F).db
docker compose start go-mailer
```

The volume name depends on your project name; list volumes with `docker volume ls`. Dokploy and Coolify can also back up volumes on a schedule.

DKIM private keys are stored in this database. Losing it means generating new keys and publishing new DNS records.

## Health checks

- `GET /healthz` returns `ok`.
- The image has a built-in `HEALTHCHECK` (`go-mailer healthcheck`), so Docker, Dokploy and Coolify show the container as healthy or unhealthy.
