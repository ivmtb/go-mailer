# Admin UI

The admin UI lives at `https://<MAIL_HOSTNAME>/admin`. It's for one administrator. The username and password come from `ADMIN_USERNAME` and `ADMIN_PASSWORD` in the environment and can't be changed from the UI.

The UI follows your system's light or dark setting and works on phones (the sidebar becomes a top bar).

| | |
|---|---|
| ![Dashboard, dark mode](images/dashboard-dark.png) | ![Dashboard on a phone](images/dashboard-mobile.png) |

## Log in

![Login](images/login.png)

After `AUTH_FAIL_BAN_COUNT` failed attempts within 10 minutes, the IP is banned for `AUTH_FAIL_BAN_MINUTES`. Sessions are kept in memory, so restarting the container logs you out.

## Dashboard

![Dashboard](images/dashboard.png)

- **Headline:** how many setup items are still open ("Almost there, 1 thing left to set up"), the hostname, and the delivery mode.
- **Tiles:** delivery rate over 14 days, and messages accepted, delivered, failed and retrying in the last 24 hours.
- **Last 14 days:** recipients per day, delivered vs failed. Hover a bar for the numbers; **View as table** shows the same data as a table.
- **Latest mail:** the six most recent deliveries. Click one for details.
- **Setup checklist:** sending domain, API key, SMTP certificate, and (in direct mode) reverse DNS. Each item links to where you fix it.
- **Test outbound port 25** (direct modes): checks whether the server can reach other mail servers.
- **Send a test email:** sends a real message from one of your domains. Use a [mail-tester.com](https://www.mail-tester.com) address to get a deliverability score.

## Setup guide

![Setup guide: DNS tab](images/setup-guide.png)

![Setup guide: HTTP API tab](images/setup-guide-api.png)

Everything needed to start sending, filled in with this server's hostname and your domains, in four tabs:

1. **DNS records:** what each record (A, PTR, DKIM, SPF, DMARC) is for and whether you need it, a live check of the server's A and PTR records, and copy-ready records for every sending domain.
2. **HTTP API:** endpoint, authentication, examples (cURL, Node.js, PHP, Python), fields and response codes.
3. **SMTP:** host, ports and username, with settings for Laravel, WordPress, Nodemailer, Django and Symfony.
4. **Website forms:** when and how to use a website-form key.

Each tab has its own link (`/admin/guide#dns`, `#api`, `#smtp`, `#forms`), and the dashboard, Domains and API keys pages link straight to the relevant tab.

## Domains

Add the domains you send from, such as `example.com`. Mail from any other domain is refused.

Each domain page shows the three DNS records to publish, as numbered steps with copy buttons and a live check:

![Domain DNS setup](images/domain-dns.png)

| Step | What it does |
|---|---|
| **DKIM** | Publishes the public half of the domain's signing key (selector `gmYYYYMM`). |
| **SPF** | Authorizes this server (direct mode) or your relay to send for the domain. |
| **DMARC** | Tells receivers what to do with mail that fails the checks. |

The progress bar at the top shows how many are verified; **Check again** re-runs the lookups. Under **Manage** you can:

- **Pause sending:** temporarily refuse mail from the domain and keep its settings.
- **Rotate DKIM key:** generate a new key and selector. Publish the new DKIM record right away, because mail is signed with it immediately.
- **Delete:** remove the domain and its DKIM key.

## API keys

![API keys](images/keys.png)

Each card shows the key's type, status, prefix (the first characters, enough to recognize it) and how many messages it sent this week.

### Creating a key

**Step 1: choose where it will be used.**

![Choose the key type](images/key-new-type.png)

- **Server or app:** your backend sends the mail. It can send to any recipient (you can restrict it) and use the HTTP API and/or SMTP. Keep it secret.
- **Website form:** a form on a public web page sends straight from the browser. It's locked to your website and your inbox, so it's safe to put in page code.

**Step 2: details.** Only the fields that type needs:

![Website form key details](images/key-new-website.png)

| Field | Server key | Website key |
|---|---|---|
| Name | yes | yes |
| Website address(es) | n/a | **required**; `*.acme.com` covers subdomains |
| Send submissions to | optional allow list | **required**; addresses or `@domain` |
| Send from domain | optional (empty = all your domains) | optional |
| Access | HTTP API and/or SMTP | HTTP API only |
| Extra restrictions | allowed client IPs/CIDRs, custom rate limits | same |

**Step 3: copy the key.** The full key is shown **once**, together with quick-start code (cURL, Node.js, SMTP settings, a Laravel `.env`, or an HTML form for website keys) with the key already filled in. GoMailer stores only a hash, so a lost key can't be recovered; create a new one.

### Key page

![Key detail](images/key-detail.png)

- **What this key can do:** its rules in plain language (sends from, sends to, used via or works on, allowed from, rate limit).
- **Activity:** messages in the last 7 days and recipients overall.
- **Use it:** code snippets for this key, with `YOUR_API_KEY` in place of the secret.
- **Recent mail from this key**, linking to the mail log filtered to this key.
- **Edit** (rules only; the secret never changes), **Pause/Resume**, and **Delete**.

## Mail log

![Mail log](images/mail-log.png)

Every recipient of every message, newest first:

- **Tabs:** All, Delivered, Retrying, Failed, Queued, Suppressed.
- **Search** by recipient, sender, subject or key name.
- Columns: status stamp, subject and recipient, sender with channel (API/SMTP) and key, attempts, the receiving server's last response, and time.

Click a message for its page:

- each recipient with status, attempts, the last SMTP response, and a **Retry** button for failed or retrying deliveries
- details: message ID, key, channel, client IP, size
- a **timeline** of everything that happened (queued, attempts, deferrals, delivery, suppression)
- headers, and the raw source if bodies are kept (`KEEP_BODIES=true`)

## Event log

Security and system events, filterable by Info, Warnings and Errors: admin logins (successful and failed), bans and blocks, rejected submissions (with the reason), domains and keys being added, changed or deleted, DKIM rotations, manual retries, and delivery problems.

## Security

- **Limits:** the active global rate limits and ban settings (from the environment).
- **Blocked IPs:** add an IP or CIDR range to block, with an optional reason. Automatic bans appear here with their expiry and can be lifted.
- **Suppressions:** addresses GoMailer won't send to, added automatically after "mailbox doesn't exist" bounces or by hand. Remove an address to allow sending to it again.

The page also shows your own IP, so you don't block yourself by accident.
