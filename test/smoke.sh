#!/bin/sh
# End-to-end smoke test for go-mailer. Run via:
#   docker compose -f docker-compose.dev.yml run --rm smoke
# Safe to run repeatedly against the same stack.
set -u
B=${GOMAILER_URL:-http://go-mailer:8080}
SMTPHOST=${GOMAILER_SMTP:-go-mailer}
MP=${MAILPIT_URL:-http://mailpit:8025}
AU=${ADMIN_USERNAME:-admin}
AP=${ADMIN_PASSWORD:-dev-password-123}
J=/tmp/jar
RUN=$(date +%s)
FAILED=0
pass() { echo "  ok   $*"; }
fail() { echo "  FAIL $*"; FAILED=1; }
die()  { echo "  FAIL $*"; exit 1; }

echo "waiting for go-mailer at $B ..."
for i in $(seq 1 60); do curl -sf "$B/healthz" >/dev/null && break; sleep 1; done
curl -sf "$B/healthz" >/dev/null || die "go-mailer not reachable"

echo "admin"
code=$(curl -s -c $J -o /dev/null -w '%{http_code}' --data-urlencode "username=$AU" --data-urlencode "password=$AP" "$B/admin/login")
[ "$code" = 303 ] || die "admin login returned $code (check ADMIN_PASSWORD)"; pass "login"
CSRF=$(curl -s -b $J "$B/admin" | sed -n 's/.*name="csrf" value="\([0-9a-f]*\)".*/\1/p' | head -1)
[ -n "$CSRF" ] || die "no CSRF token"

curl -s -b $J -o /dev/null -d "csrf=$CSRF&name=example.test" "$B/admin/domains"   # ignored if it exists
curl -s -b $J "$B/admin/domains" | grep -q "example.test" && pass "domain example.test" || fail "domain"

KA=$(curl -s -b $J -d "csrf=$CSRF&name=smoke-server-$RUN&domains=example.test&allow_api=on&allow_smtp=on" "$B/admin/keys" | grep -o 'gm_[A-Za-z0-9]\{40\}' | head -1)
[ -n "$KA" ] && pass "server key" || die "could not create server key"
KB=$(curl -s -b $J --data-urlencode "recipients=info@example.test" --data-urlencode "origins=https://site.example.test" \
     -d "csrf=$CSRF&name=smoke-browser-$RUN&allow_api=on" "$B/admin/keys" | grep -o 'gm_[A-Za-z0-9]\{40\}' | head -1)
[ -n "$KB" ] && pass "browser key (fixed recipient + origin)" || die "could not create browser key"

api() { curl -s -o /tmp/out -w '%{http_code}' -X POST "$B/api/v1/send" -H "Content-Type: application/json" "$@"; }
expect() { # expect <code> <label> <curl args...>
  want=$1; label=$2; shift 2
  got=$(api "$@")
  [ "$got" = "$want" ] && pass "$label ($got)" || fail "$label: expected $want, got $got $(cat /tmp/out)"
}

echo "http api"
expect 202 "send with server key" -H "Authorization: Bearer $KA" \
  -d "{\"from\":\"Acme <no-reply@example.test>\",\"to\":\"user@example.org\",\"subject\":\"Smoke $RUN reset\",\"text\":\"plain\",\"html\":\"<b>html</b>\"}"
expect 401 "invalid key" -H "Authorization: Bearer gm_nope" -d '{}'
expect 403 "sender domain not configured" -H "Authorization: Bearer $KA" -d '{"from":"x@not-allowed.test","to":"u@example.org","subject":"s","text":"t"}'
expect 403 "server key used from a browser" -H "Authorization: Bearer $KA" -H "Origin: https://site.example.test" -d '{"from":"x@example.test","to":"u@example.org","subject":"s","text":"t"}'
expect 403 "browser key, wrong origin" -H "Authorization: Bearer $KB" -H "Origin: https://evil.test" -d '{"from":"x@example.test","to":"info@example.test","subject":"s","text":"t"}'
expect 403 "browser key, other recipient" -H "Authorization: Bearer $KB" -H "Origin: https://site.example.test" -d '{"from":"x@example.test","to":"victim@example.org","subject":"s","text":"t"}'
expect 202 "contact form with browser key" -H "Authorization: Bearer $KB" -H "Origin: https://site.example.test" \
  -d "{\"from\":\"Website <form@example.test>\",\"to\":\"info@example.test\",\"reply_to\":\"visitor@example.org\",\"subject\":\"Smoke $RUN contact\",\"text\":\"Hello\"}"
code=$(curl -s -o /dev/null -w '%{http_code}' -X OPTIONS "$B/api/v1/send" -H "Origin: https://site.example.test" -H "Access-Control-Request-Method: POST")
[ "$code" = 204 ] && pass "CORS preflight" || fail "CORS preflight ($code)"

echo "smtp"
printf 'From: App <app@example.test>\r\nTo: smtp@example.org\r\nBcc: hidden@example.org\r\nSubject: Smoke %s smtp\r\n\r\nLogin link\r\n' "$RUN" > /tmp/mail.txt
curl -s --url "smtp://$SMTPHOST:587" --ssl-reqd -k --mail-from app@example.test --mail-rcpt smtp@example.org --user "gomail:$KA" -T /tmp/mail.txt \
  && pass "587 STARTTLS" || fail "587 STARTTLS"
curl -s --url "smtps://$SMTPHOST:465" -k --mail-from app@example.test --mail-rcpt smtps@example.org --user "gomail:$KA" -T /tmp/mail.txt \
  && pass "465 TLS" || fail "465 TLS"
curl -s --url "smtp://$SMTPHOST:587" --ssl-reqd -k --mail-from app@example.test --mail-rcpt x@example.org --user "gomail:wrong" -T /tmp/mail.txt 2>/dev/null \
  && fail "wrong password accepted" || pass "wrong password rejected"
curl -s --url "smtp://$SMTPHOST:587" --ssl-reqd -k --mail-from app@evil.test --mail-rcpt x@example.org --user "gomail:$KA" -T /tmp/mail.txt 2>/dev/null \
  && fail "foreign sender domain accepted" || pass "foreign sender domain rejected"

echo "delivery (Mailpit)"
sleep 3
for s in reset contact smtp; do
  ID=$(curl -s "$MP/api/v1/search?query=subject:%22Smoke%20$RUN%20$s%22" | grep -o '"ID":"[^"]*"' | head -1 | cut -d'"' -f4)
  if [ -z "$ID" ]; then fail "'$s' message not in Mailpit"; continue; fi
  RAW=$(curl -s "$MP/api/v1/message/$ID/raw")
  echo "$RAW" | grep -q "^DKIM-Signature:" && echo "$RAW" | grep -q "d=example.test;" && pass "'$s' delivered + DKIM signed" || fail "'$s' missing DKIM"
  [ "$s" = smtp ] && { echo "$RAW" | grep -qi "hidden@example.org" && fail "Bcc leaked" || pass "Bcc stripped"; }
done

echo "admin pages"
for p in "" /guide /domains /domains/1 /keys /keys/new "/keys/new?type=server" "/keys/new?type=browser" /keys/1 /keys/1/edit /security /logs "/logs?key=1&status=sent" /messages/1 /events "/events?level=warn"; do
  c=$(curl -s -b $J -o /dev/null -w '%{http_code}' "$B/admin$p"); [ "$c" = 200 ] || fail "/admin$p → $c"
done; pass "all pages render"

echo
if [ $FAILED = 0 ]; then echo "ALL PASSED. Look at the mail in Mailpit: http://localhost:8025"; else echo "SOME CHECKS FAILED"; exit 1; fi
