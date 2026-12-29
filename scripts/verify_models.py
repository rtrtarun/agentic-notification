"""Checks a running Go service that uses a real language model (milestone 49b).

Start the service with a model, then run this script. For Ollama:

    ATTENTION_PROVIDER=ollama OLLAMA_URL=http://ollama:11434 OLLAMA_MODEL=llama3.2:1b \\
        docker compose --profile verification up -d
    python scripts/verify_models.py --provider ollama --breaker

For Claude, set ANTHROPIC_API_KEY, ATTENTION_PROVIDER=claude and
ATTENTION_MAX_CALLS_PER_MIN=20 for the service, then use --provider claude.
A Claude run costs money. The owner runs it.

The script sends signed GitHub webhooks and checks classify, explain, digest and
a critical event. It reports latency and the fallback rate. With --breaker it
stops and starts the Compose Ollama server and checks the circuit breaker.
The environment can give API_KEY and GITHUB_WEBHOOK_SECRET. The defaults are the
local Compose values. Standard library only. Exits 1 if a check fails.
"""

import argparse
import hashlib
import hmac
import json
import os
import secrets
import subprocess
import sys
import time
import urllib.error
import urllib.request

MAX_EVENTS = 20          # keeps one run far under the cap below
CALL_CAP = 200           # owner decision D1
BREAKER_EVENTS = 4       # more than the breaker threshold of 3
BREAKER_COOLDOWN_S = 31  # the breaker tries again after 30 s
HTTP_TIMEOUT_S = 90

failures = []


def check(ok, what):
    print("%s  %s" % ("pass" if ok else "FAIL", what))
    if not ok:
        failures.append(what)


def request(args, method, path, data=None, headers=None):
    req = urllib.request.Request(args.url + path, data=data, headers=headers or {}, method=method)
    req.add_header("X-API-Key", args.key)
    try:
        with urllib.request.urlopen(req, timeout=HTTP_TIMEOUT_S) as resp:
            return resp.status, json.loads(resp.read() or b"null")
    except urllib.error.HTTPError as err:
        return err.code, {}


def model_status(args):
    status, body = request(args, "GET", "/api/attention/status")
    if status != 200:
        sys.exit("GET /api/attention/status answered %s. Use an admin key." % status)
    return body


def webhook(args, event_type, payload):
    """Sends one signed GitHub webhook and returns the answer and its duration."""
    data = json.dumps(payload).encode()
    signature = hmac.new(args.webhook_secret.encode(), data, hashlib.sha256).hexdigest()
    start = time.monotonic()
    status, body = request(args, "POST", "/webhooks/github", data, {
        "Content-Type": "application/json",
        "X-GitHub-Event": event_type,
        "X-GitHub-Delivery": "verify-" + secrets.token_hex(8),
        "X-Hub-Signature-256": "sha256=" + signature,
    })
    took = time.monotonic() - start
    if status != 202:
        sys.exit("POST /webhooks/github answered %s" % status)
    return body, took


def pull_request(args, run, number):
    """A standard event. The default rule lets attention refine it."""
    return webhook(args, "pull_request", {
        "action": "labeled",
        "repository": {"full_name": "verify/%s-%d" % (run, number)},
        "pull_request": {"number": number, "title": "Update dependencies, batch %d" % number},
        "sender": {"login": "renovate[bot]", "type": "Bot"},
    })


def classify(args, run):
    name = model_status(args)["model"]
    times, answered = [], 0
    last = ""
    for number in range(1, args.events + 1):
        body, took = pull_request(args, run, number)
        times.append(took)
        answered += name in json.dumps(body)
        last = body["eventId"]
    times.sort()
    check(answered > 0, "classify: the model answered %d of %d events" % (answered, args.events))
    print("      latency of the request: median %.2f s, slowest %.2f s" % (times[len(times) // 2], times[-1]))
    print("      fallback rate: %d%%" % round(100 * (args.events - answered) / args.events))
    return last


def explain_and_digest(args, run, event_id):
    status, body = request(args, "GET", "/api/explain/" + event_id)
    check(status == 200 and body.get("source") in ("model", "heuristic"),
          "explain: answered %s, written by %s" % (status, body.get("source")))
    # A star is background by rule, so the digest has one held event at least.
    webhook(args, "star", {"action": "created", "repository": {"full_name": "verify/" + run}})
    status, body = request(args, "POST", "/api/digests/generate")
    source = (body.get("digest") or {}).get("source")
    check(status == 201, "digest: answered %s, written by %s" % (status, source))


def critical(args, run):
    before = model_status(args)["calls"]
    body, _ = webhook(args, "security_advisory",
                      {"action": "published", "repository": {"full_name": "verify/" + run}})
    check(body.get("attentionClass") == "critical", "critical: the class is critical")
    check((body.get("decisionState") or {}).get("status") == "sent", "critical: sent inline")
    status, explanation = request(args, "GET", "/api/explain/" + body["eventId"])
    check(status == 200 and explanation.get("source") == "heuristic",
          "critical: the heuristic wrote the explanation")
    made = model_status(args)["calls"] - before
    check(made == 0, "critical: %d model calls" % made)


def compose(*words):
    subprocess.run(["docker", "compose", "--profile", "verification", *words], check=True)


def breaker(args, run):
    compose("stop", "ollama")
    try:
        for number in range(BREAKER_EVENTS):
            pull_request(args, run + "-down", number)
        state = model_status(args)["breaker"]
        check(state == "open", "breaker: %s after Ollama stopped" % state)
    finally:
        compose("start", "ollama")
    time.sleep(BREAKER_COOLDOWN_S)
    # The first call loads the model again. It can be slower than the deadline.
    for number in range(BREAKER_EVENTS):
        pull_request(args, run + "-up", number)
        state = model_status(args)["breaker"]
        if state == "closed":
            break
        time.sleep(BREAKER_COOLDOWN_S)
    check(state == "closed", "breaker: %s after Ollama started" % state)


def main():
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--url", default="http://localhost:8080")
    parser.add_argument("--provider", required=True, choices=["ollama", "claude"])
    parser.add_argument("--events", type=int, default=5, help="events to classify (1 to %d)" % MAX_EVENTS)
    parser.add_argument("--breaker", action="store_true", help="stop and start the Compose Ollama server")
    args = parser.parse_args()
    args.key = os.environ.get("API_KEY", "local-dev-key")
    args.webhook_secret = os.environ.get("GITHUB_WEBHOOK_SECRET", "local-dev-webhook-secret")
    if not 1 <= args.events <= MAX_EVENTS:
        parser.error("--events must be from 1 to %d" % MAX_EVENTS)
    if args.breaker and args.provider != "ollama":
        parser.error("--breaker works with Ollama only")

    start = model_status(args)
    if start["provider"] != args.provider:
        sys.exit("the service uses %s, not %s" % (start["provider"], args.provider))
    run = secrets.token_hex(4)
    print("model: %s, date: %s" % (start["model"], time.strftime("%Y-%m-%d")))

    event_id = classify(args, run)
    explain_and_digest(args, run, event_id)
    critical(args, run)
    if args.breaker:
        breaker(args, run)

    end = model_status(args)
    used = end["calls"] - start["calls"]
    check(used <= CALL_CAP, "spend: %d model calls in this run (cap %d)" % (used, CALL_CAP))
    print("      fallbacks in this run: %d" % (end["fallbacks"] - start["fallbacks"]))
    if failures:
        sys.exit(1)


if __name__ == "__main__":
    main()
