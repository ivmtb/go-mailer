# Getting started (local)

The dev stack runs GoMailer together with [Mailpit](https://mailpit.axllent.org), a fake mail server that catches every message. Nothing leaves your machine. You only need Docker.

## 1. Start the stack

```bash
git clone https://github.com/ivmtb/go-mailer.git
cd go-mailer
docker compose -f docker-compose.dev.yml up --build -d
```

| What | Where |
|---|---|
| Admin UI | http://localhost:8080/admin, login `admin` / `dev-password-123` |
| Mailpit (caught mail) | http://localhost:8025 |
| SMTP | `localhost:587` (STARTTLS) and `localhost:465` (TLS) |

In this stack, GoMailer uses `DELIVERY_MODE=relay` with Mailpit as the relay, and it uses a self-signed certificate for SMTP. Turn off certificate verification in your SMTP client when testing locally.

## 2. Add a sending domain

1. Open **Domains** and add `example.test`.
2. The domain page lists DKIM, SPF and DMARC records. Locally the DNS checks fail, which is expected: `example.test` doesn't exist. Mail is still DKIM-signed.

## 3. Create an API key

1. Open **API keys** and click **New API key**.
2. Pick **Server or app**, give it a name and click **Create key**.
3. Copy the key from the next screen. **It is shown only once.** The quick-start snippets there already contain it.

## 4. Send a message

With the HTTP API:

```bash
curl -X POST http://localhost:8080/api/v1/send \
  -H "Authorization: Bearer gm_YOUR_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "from": "App <no-reply@example.test>",
    "to": "you@example.org",
    "subject": "Hello",
    "text": "It works"
  }'
```

Or with SMTP, using [swaks](https://github.com/jetmore/swaks):

```bash
swaks --server localhost:587 --tls --tls-verify=no \
  --auth-user gomail --auth-password gm_YOUR_KEY \
  --from no-reply@example.test --to you@example.org \
  --header "Subject: Hello over SMTP" --body "It works"
```

Then:

- Open **Mailpit** to see the message, including its `DKIM-Signature` header.
- Open **Mail log** in the admin UI to see its status and the relay's response.

## 5. Run the automated smoke test

The smoke test logs in, adds `example.test`, creates a server key and a website-form key, sends through the API and both SMTP ports, checks that the rules refuse what they should, confirms the mail reached Mailpit with a DKIM signature, and loads every admin page.

```bash
docker compose -f docker-compose.dev.yml run --rm smoke
```

It ends with `ALL PASSED` and is safe to run repeatedly.

## Useful commands

```bash
docker compose -f docker-compose.dev.yml logs -f go-mailer   # follow logs
docker compose -f docker-compose.dev.yml up --build -d       # rebuild after code changes
docker compose -f docker-compose.dev.yml down                # stop, keep data
docker compose -f docker-compose.dev.yml down -v             # stop and wipe all data
```

## Next steps

- [Deploy it](deployment.md) on a real server.
- Read the [HTTP API and SMTP reference](sending-email.md).
- Take the [Admin UI tour](admin-ui.md).
