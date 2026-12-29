#!/usr/bin/env python3
"""Checks real delivery providers end to end against running services (milestone 49c).

Start the service with the real provider settings (SMTP_*, NOVU_*, SMS_*, AWS_*). Then run:

    python scripts/verify_delivery.py --go http://localhost:8080 --expect email,sms
    python scripts/verify_delivery.py --go http://localhost:8080 --expect email,sms --send

Without --send, the script only reads: /health and the channel list. With --send, it sends REAL
messages: one channel test for each expected channel, then one critical event. The critical event
goes to every configured channel. Use one test address and one test number.

For each service it checks that the expected channels are configured, that the critical event is
answered `sent` in the same request, and that the delivery log has a direct row with the status
`sent`. With --log-file, it also checks that the service log holds none of the values of
LIVE_EMAIL_TO, LIVE_SMS_TO, LIVE_SMTP_PASSWORD, LIVE_NOVU_API_KEY, LIVE_AWS_SECRET_ACCESS_KEY
and LIVE_AWS_SESSION_TOKEN. Set each one to the value that the service uses. The script prints
none of them.

The API key comes from VERIFY_API_KEY and the webhook secret from VERIFY_WEBHOOK_SECRET (the
local Compose defaults when unset). Standard library only. Exits 1 on the first failed check.
"""

import argparse
import hashlib
import hmac
import json
import os
import secrets
import sys
import time
import urllib.error
import urllib.request

PRIVATE = ["LIVE_EMAIL_TO", "LIVE_SMS_TO", "LIVE_SMTP_PASSWORD", "LIVE_NOVU_API_KEY",
           "LIVE_AWS_SECRET_ACCESS_KEY", "LIVE_AWS_SESSION_TOKEN"]
CHANNELS = ("email", "slack", "teams", "sms")


class CheckFailed(Exception):
    """One check did not hold."""


def check(condition, message):
    if not condition:
        raise CheckFailed(message)


def request(url, headers, data=None):
    """Returns the status and the decoded JSON body (None when the body is not JSON)."""
    req = urllib.request.Request(url, data=data, headers=headers, method="GET" if data is None else "POST")
    try:
        with urllib.request.urlopen(req, timeout=90) as resp:
            status, raw = resp.status, resp.read()
    except urllib.error.HTTPError as err:
        status, raw = err.code, err.read()
    except (urllib.error.URLError, TimeoutError) as err:
        raise CheckFailed("cannot reach %s (%s)" % (url, type(err).__name__))
    try:
        return status, json.loads(raw or b"null")
    except ValueError:
        return status, None


def no_private_value(text, where):
    for name in PRIVATE:
        value = os.environ.get(name, "")
        check(not value or value not in text, "%s holds the value of %s" % (where, name))


def verify(base, key, webhook_secret, expected, send):
    headers = {"X-API-Key": key}
    status, _ = request(base + "/health", {})
    check(status == 200, "/health answered %d" % status)

    status, body = request(base + "/api/channels", headers)
    check(status == 200, "/api/channels answered %d" % status)
    channels = {c["id"]: c for c in body["channels"]}
    for name in expected:
        check(channels.get(name, {}).get("configured"), "channel %s is not configured" % name)
    no_private_value(json.dumps(body), "the channel list")
    print("  channels configured: " + ", ".join(expected))
    if not send:
        print("  no message sent (add --send to send real messages)")
        return

    for name in expected:
        status, _ = request("%s/api/channels/%s/test" % (base, name), headers, b"{}")
        check(status == 200, "the test send of %s answered %d; read the service log" % (name, status))
        print("  test send accepted: " + name)

    delivery_id = "verify-delivery-" + secrets.token_hex(6)
    payload = json.dumps({"action": "published", "repository": {"full_name": "live/check"}}).encode()
    signature = "sha256=" + hmac.new(webhook_secret.encode(), payload, hashlib.sha256).hexdigest()
    start = time.monotonic()
    status, body = request(base + "/webhooks/github", {
        "Content-Type": "application/json", "X-GitHub-Event": "security_advisory",
        "X-GitHub-Delivery": delivery_id, "X-Hub-Signature-256": signature}, payload)
    took = time.monotonic() - start
    check(status == 202, "the critical event answered %d; read the service log" % status)
    check(body.get("attentionClass") == "critical", "the event is not critical")
    check(body.get("decisionState", {}).get("status") == "sent", "the critical event is not `sent`")
    print("  critical event sent in the request, %.2f s" % took)

    status, log = request(base + "/api/deliveries?limit=200", headers)
    check(status == 200, "/api/deliveries answered %d" % status)
    rows = [d for d in log["deliveries"] if d.get("eventId") == body["eventId"]]
    check(rows, "the delivery log has no row for the critical event")
    check(all(d.get("direct") and d.get("status") == "sent" for d in rows),
          "the critical event has a row that is not direct and sent")
    no_private_value(json.dumps(log), "the delivery log")
    print("  delivery log: direct and sent")


def main():
    parser = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    parser.add_argument("--go", default="http://localhost:8080", help="Go service; empty to skip")
    parser.add_argument("--java", default="", help="Java service, for example http://localhost:8081")
    parser.add_argument("--expect", default="email", help="comma list of " + ", ".join(CHANNELS))
    parser.add_argument("--send", action="store_true", help="send real messages")
    parser.add_argument("--log-file", action="append", default=[], help="service log to check; repeatable")
    args = parser.parse_args()

    expected = [c.strip() for c in args.expect.split(",") if c.strip()]
    unknown = [c for c in expected if c not in CHANNELS]
    if unknown or not expected:
        parser.error("--expect takes a comma list of " + ", ".join(CHANNELS))
    key = os.environ.get("VERIFY_API_KEY", "local-dev-key")
    webhook_secret = os.environ.get("VERIFY_WEBHOOK_SECRET", "local-dev-webhook-secret")

    try:
        for name, base in (("Go", args.go), ("Java", args.java)):
            if base:
                print("%s service" % name)
                verify(base.rstrip("/"), key, webhook_secret, expected, args.send)
        for path in args.log_file:
            with open(path, encoding="utf-8", errors="replace") as f:
                no_private_value(f.read(), path)
            missing = [n for n in PRIVATE[:2] if not os.environ.get(n)]
            if missing:
                print("log %s: not checked for %s (not set)" % (path, ", ".join(missing)))
            else:
                print("log %s: no contact value and no secret found" % path)
    except CheckFailed as err:
        print("FAILED: %s" % err)
        return 1
    print("RESULT: PASSED")
    return 0


if __name__ == "__main__":
    sys.exit(main())
