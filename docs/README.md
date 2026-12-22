# GoMailer documentation

GoMailer is a small, self-hosted **transactional email** service: contact forms, password resets, login links, notifications. It runs as one Go binary in one container, with an SQLite file for storage, and accepts mail over an HTTP API and SMTP.

![Dashboard](images/dashboard.png)

## Contents

| Guide | What it covers |
|---|---|
| [Features](features.md) | What GoMailer does, and what it deliberately doesn't |
| [Getting started](getting-started.md) | Run it locally with Mailpit in five minutes |
| [Deployment](deployment.md) | Dokploy, Coolify, plain Docker, DNS, TLS, direct delivery vs relay |
| [Configuration](configuration.md) | Every environment variable |
| [Sending email](sending-email.md) | HTTP API reference, SMTP settings, framework examples, website forms |
| [Admin UI](admin-ui.md) | A tour of every screen |
| [Security](security.md) | API keys, restrictions, rate limits, bans, privacy |
| [Troubleshooting](troubleshooting.md) | Common problems and how to fix them |
| [Development](development.md) | Architecture, code layout, tests |

## The short version

```bash
# 1. Run it locally (Docker only)
docker compose -f docker-compose.dev.yml up --build -d
# Admin UI:  http://localhost:8080/admin   (admin / dev-password-123)
# Mailpit:   http://localhost:8025

# 2. Add a domain and create an API key in the admin UI, then:
curl -X POST http://localhost:8080/api/v1/send \
  -H "Authorization: Bearer gm_YOUR_KEY" \
  -H "Content-Type: application/json" \
  -d '{"from":"App <no-reply@example.test>","to":"you@example.org","subject":"Hello","text":"It works"}'
```

For production, follow [Deployment](deployment.md).
