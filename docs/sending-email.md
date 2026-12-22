# Sending email

GoMailer accepts mail in two ways:

- **HTTP API**: one JSON request. Best for your own backend code.
- **SMTP**: for apps and plugins that already speak SMTP (WordPress, Laravel, Django, Nodemailer…).

Both need an **API key** (create one under **API keys** in the admin UI). The admin UI also has a **Setup guide** page with every snippet below filled in with your server's hostname and domains.

## HTTP API

```
POST https://mail.example.com/api/v1/send
Authorization: Bearer gm_…          (or  X-API-Key: gm_…)
Content-Type: application/json
```

### Request body

| Field | Type | Required | Notes |
|---|---|---|---|
| `from` | string | yes | `addr` or `Name <addr>`. The domain must be added in GoMailer and allowed for the key. |
| `to` | string or array | one of to/cc/bcc | |
| `cc` | string or array | | |
| `bcc` | string or array | | Delivered, but never shown in the message headers. |
| `reply_to` | string or array | | For example, the visitor's address in a contact form. |
| `subject` | string | yes | |
| `text` | string | text or html | Plain-text body. |
| `html` | string | text or html | HTML body. Sending both creates `multipart/alternative`, which is best for inbox placement. |
| `headers` | object | | Only `X-*`, `In-Reply-To`, `References`, `List-Unsubscribe`, `List-Unsubscribe-Post`, `List-Id`, `Auto-Submitted` and `Precedence`. |
| `attachments` | array | | `[{ "filename": "invoice.pdf", "content": "<base64>", "content_type": "application/pdf" }]` |

Limits: `MAX_RECIPIENTS` recipients per message (default 50) and `MAX_MESSAGE_MB` request size (default 10 MB).

### Responses

| Status | Body | Meaning |
|---|---|---|
| `202` | `{"status":"queued","id":12,"message_id":"<…@mail.example.com>","queued":["user@example.org"],"suppressed":[]}` | Accepted. Delivery happens in the background. |
| `400` | `{"error":"invalid JSON: …"}` | The body isn't valid JSON. |
| `401` | `{"error":"invalid or missing API key"}` | |
| `403` | `{"error":"…"}` | Refused by a rule: sender domain, recipient, website/origin, IP, the key isn't enabled for the API, or the client is blocked. |
| `413` | `{"error":"request body too large"}` | |
| `422` | `{"error":"…"}` | Missing field or invalid address. |
| `429` | `{"error":"rate limit exceeded"}` | Rate limited; retry after 60 seconds (`Retry-After` header). |

Recipients on the suppression list are returned in `suppressed` and are not sent to. A `202` means the message was queued, not delivered; follow it in the **Mail log**.

### Examples

**cURL**

```bash
curl -X POST https://mail.example.com/api/v1/send \
  -H "Authorization: Bearer $GOMAILER_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "from": "Acme <no-reply@example.com>",
    "to": "user@example.org",
    "subject": "Reset your password",
    "text": "Reset it here: https://app.example.com/reset/abc",
    "html": "<p><a href=\"https://app.example.com/reset/abc\">Reset your password</a></p>"
  }'
```

**Node.js**

```js
const res = await fetch("https://mail.example.com/api/v1/send", {
  method: "POST",
  headers: {
    "Authorization": `Bearer ${process.env.GOMAILER_KEY}`,
    "Content-Type": "application/json",
  },
  body: JSON.stringify({
    from: "Acme <no-reply@example.com>",
    to: user.email,
    subject: "Your login link",
    html: `<a href="${link}">Log in to Acme</a>`,
  }),
});
if (!res.ok) throw new Error((await res.json()).error);
```

**PHP**

```php
$ch = curl_init("https://mail.example.com/api/v1/send");
curl_setopt_array($ch, [
    CURLOPT_POST           => true,
    CURLOPT_RETURNTRANSFER => true,
    CURLOPT_HTTPHEADER     => [
        "Authorization: Bearer " . getenv("GOMAILER_KEY"),
        "Content-Type: application/json",
    ],
    CURLOPT_POSTFIELDS     => json_encode([
        "from"    => "Acme <no-reply@example.com>",
        "to"      => $user->email,
        "subject" => "Reset your password",
        "html"    => "<a href=\"$link\">Reset your password</a>",
    ]),
]);
$response = curl_exec($ch);
$status   = curl_getinfo($ch, CURLINFO_HTTP_CODE); // 202 = queued
```

**Python**

```python
import os, requests

r = requests.post(
    "https://mail.example.com/api/v1/send",
    headers={"Authorization": f"Bearer {os.environ['GOMAILER_KEY']}"},
    json={
        "from": "Acme <no-reply@example.com>",
        "to": user.email,
        "subject": "Your login link",
        "text": f"Log in: {link}",
    },
    timeout=10,
)
r.raise_for_status()
```

**Go**

```go
body, _ := json.Marshal(map[string]any{
	"from":    "Acme <no-reply@example.com>",
	"to":      user.Email,
	"subject": "Your login link",
	"text":    "Log in: " + link,
})
req, _ := http.NewRequest("POST", "https://mail.example.com/api/v1/send", bytes.NewReader(body))
req.Header.Set("Authorization", "Bearer "+os.Getenv("GOMAILER_KEY"))
req.Header.Set("Content-Type", "application/json")
res, err := http.DefaultClient.Do(req) // expect 202
```

**Attachment**

```json
{
  "from": "Billing <billing@example.com>",
  "to": "customer@example.org",
  "subject": "Your invoice",
  "text": "Invoice attached.",
  "attachments": [
    { "filename": "invoice-1042.pdf", "content": "JVBERi0xLjQK…", "content_type": "application/pdf" }
  ]
}
```

## SMTP

| Setting | Value |
|---|---|
| Host | `mail.example.com` (your `MAIL_HOSTNAME`) |
| Port | `587` with STARTTLS (recommended), or `465` with SSL/TLS |
| Username | `gomail` (`SMTP_USERNAME`) |
| Password | an API key with **SMTP** access |
| From | any address on an allowed domain |

Rules:

- The envelope sender (`MAIL FROM`) and the `From:` header must both be on an allowed domain.
- Authentication is required, and it only works after TLS (STARTTLS on 587 or TLS on 465).
- `Bcc:` headers are removed; existing `DKIM-Signature` and `Return-Path` headers are replaced.
- Rejections happen during the SMTP session (at `MAIL FROM`, `RCPT TO` or `DATA`), so your app sees the error right away.

**Laravel** (`.env`)

```env
MAIL_MAILER=smtp
MAIL_HOST=mail.example.com
MAIL_PORT=587
MAIL_USERNAME=gomail
MAIL_PASSWORD=gm_…
MAIL_ENCRYPTION=tls
MAIL_FROM_ADDRESS=no-reply@example.com
MAIL_FROM_NAME="${APP_NAME}"
```

**WordPress**

Install **WP Mail SMTP** or **FluentSMTP**, choose "Other SMTP", and enter: host `mail.example.com`, encryption TLS, port 587, authentication on, username `gomail`, password = API key, from email `wordpress@example.com` with "Force from email" turned on.

**Nodemailer**

```js
import nodemailer from "nodemailer";

const transporter = nodemailer.createTransport({
  host: "mail.example.com",
  port: 587,
  secure: false, // STARTTLS; for port 465 use secure: true
  auth: { user: "gomail", pass: process.env.GOMAILER_KEY },
});

await transporter.sendMail({
  from: "Acme <no-reply@example.com>",
  to: user.email,
  subject: "Your login link",
  text: `Log in: ${link}`,
});
```

**Django** (`settings.py`)

```python
EMAIL_BACKEND = "django.core.mail.backends.smtp.EmailBackend"
EMAIL_HOST = "mail.example.com"
EMAIL_PORT = 587
EMAIL_USE_TLS = True
EMAIL_HOST_USER = "gomail"
EMAIL_HOST_PASSWORD = os.environ["GOMAILER_KEY"]
DEFAULT_FROM_EMAIL = "no-reply@example.com"
```

**Symfony** (`.env`)

```env
MAILER_DSN=smtp://gomail:gm_…@mail.example.com:587
```

**Rails** (`config/environments/production.rb`)

```ruby
config.action_mailer.delivery_method = :smtp
config.action_mailer.smtp_settings = {
  address: "mail.example.com", port: 587,
  user_name: "gomail", password: ENV["GOMAILER_KEY"],
  authentication: :plain, enable_starttls_auto: true
}
```

**Command line** ([swaks](https://github.com/jetmore/swaks))

```bash
swaks --server mail.example.com:587 --tls \
  --auth-user gomail --auth-password "$GOMAILER_KEY" \
  --from no-reply@example.com --to you@example.org \
  --header "Subject: Test" --body "Hello"
```

## Contact forms straight from the browser

Anything in a web page is public, so create a **Website form** key (API keys → New API key → Website form) with:

- **Website address:** `https://acme.com`. Requests whose `Origin` doesn't match are refused. `*.acme.com` covers subdomains.
- **Send submissions to:** `info@acme.com`. The key can't send to anyone else.

GoMailer shows a ready-made form with the key filled in after you create the key. It looks like this:

```html
<form id="contact">
  <input name="name" placeholder="Name" required>
  <input name="email" type="email" placeholder="Email" required>
  <textarea name="message" placeholder="Message" required></textarea>
  <button>Send</button>
</form>
<script>
document.getElementById("contact").addEventListener("submit", async (e) => {
  e.preventDefault();
  const f = e.target;
  const res = await fetch("https://mail.example.com/api/v1/send", {
    method: "POST",
    headers: { "Authorization": "Bearer gm_…", "Content-Type": "application/json" },
    body: JSON.stringify({
      from: "Website <form@acme.com>",
      to: "info@acme.com",
      reply_to: f.email.value,
      subject: "New message from " + f.name.value,
      text: f.message.value,
    }),
  });
  alert(res.ok ? "Thanks! Your message was sent." : "Sorry, something went wrong.");
});
</script>
```

If someone copies the key, the worst they can do is send mail to you, from your site, within the rate limits.

If the form posts to your own backend first, use a **server** key from the backend instead, so the key never reaches the browser.

### How origins are checked

| Key has websites? | Request has `Origin`/`Referer`? | Result |
|---|---|---|
| No (server key) | No | Allowed |
| No (server key) | Yes | **Refused**: server keys can't be used from browsers |
| Yes | Matching | Allowed (with CORS headers) |
| Yes | Not matching or missing | **Refused** |

CORS preflight requests (`OPTIONS`) succeed when any active key allows the requesting origin.

## Delivery and retries

- A `202` or SMTP `250` means the message is queued.
- Workers deliver each recipient separately (direct to MX, or through the relay).
- **Temporary failures** (`4xx`, timeouts, connection errors) are retried after 1m, 5m, 15m, 1h, 4h, 8h, 12h and then every 24h, up to `MAX_ATTEMPTS` (default 8). The status shows as **retrying**.
- **Permanent failures** (`5xx`) are marked **failed** immediately. If the reason is that the mailbox doesn't exist (`5.1.x`), the address goes on the **suppression list**, and later sends to it are skipped.
- Failed or retrying deliveries can be retried by hand from the message page, as long as the body hasn't been purged yet.
