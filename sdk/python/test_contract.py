"""Replays the SDK test contract (``sdk/contract/*.json``) against ``agentpulse.py``.

This is the reference runner: the format is described in ``sdk/contract/README.md``, and the
TypeScript and Go runners follow it. Standard library only; run with ``python -m unittest``.

- Fake-mode files run against a local fake server that records each request and answers as
  the file says. No network leaves the machine.
- Live-mode files (``"mode": "live"``) run against a real service. They run only when
  ``SDK_LIVE_URL`` is set; ``sdk/contract/start-service.sh`` sets it (and ``SDK_LIVE_KEY``).
  Without it they are skipped.
"""

from __future__ import annotations

import glob
import json
import logging
import os
import re
import socket
import threading
import time
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any, Dict, List, Optional

from agentpulse import AgentPulse, AgentPulseError

CONTRACT_DIR = os.path.normpath(os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "contract"))
#: The API key every fake-mode case uses. Files may check it in X-API-Key.
FAKE_KEY = "sdk-contract-key"
LIVE_URL_ENV = "SDK_LIVE_URL"
LIVE_KEY_ENV = "SDK_LIVE_KEY"
DEFAULT_LIVE_KEY = "sdk-live-key"

_MISSING = object()

#: Neutral telemetry argument names, mapped to this SDK's keyword arguments.
_TELEMETRY = {
    "toolName": "tool_name",
    "attempt": "attempt",
    "durationMs": "duration_ms",
    "tokensIn": "tokens_in",
    "tokensOut": "tokens_out",
    "costUsd": "cost_usd",
    "confidence": "confidence",
}
_TELEMETRY_ARGS = set(_TELEMETRY)

#: The arguments each step may have, so a misspelt argument fails the file.
_STEP_ARGS = {
    "run.start": {"traceId", "repository"},
    "run.plan": _TELEMETRY_ARGS,
    "run.reflect": _TELEMETRY_ARGS,
    "run.complete": _TELEMETRY_ARGS,
    "run.retry": _TELEMETRY_ARGS,
    "run.needsApproval": _TELEMETRY_ARGS | {"what"},
    "run.event": _TELEMETRY_ARGS | {"eventType", "stepKind", "severity", "payload"},
    "run.tool": _TELEMETRY_ARGS | {"outcome", "errorMessage"},
    "publish": {"event"},
    "traces": {"limit"},
    "trace": {"traceId"},
    "explain": {"eventId"},
    "notify": {"agentName", "title", "message", "emailRecipients", "slackWebhookUrls", "teamsWebhookUrls"},
}
_CLIENT_OPTIONS = {"agentName", "source", "timeoutMs", "raiseErrors", "apiKey"}


class _ToolFailure(Exception):
    """The error a contract case raises inside a timed tool call (``outcome: "error"``)."""


# -- the fake server ---------------------------------------------------------------------


class FakeServer:
    """Answers with the file's ``server`` list in order (the last one repeats) and records requests."""

    def __init__(self, answers: List[Dict[str, Any]]) -> None:
        self.answers = answers
        self.requests: List[Dict[str, Any]] = []
        self._lock = threading.Lock()
        self._stopping = threading.Event()
        outer = self

        class Handler(BaseHTTPRequestHandler):
            def _answer(self) -> None:
                length = int(self.headers.get("Content-Length") or 0)
                raw = self.rfile.read(length) if length else b""
                with outer._lock:
                    index = min(len(outer.requests), len(outer.answers) - 1)
                    outer.requests.append({
                        "method": self.command,
                        "path": self.path,
                        "headers": {name.lower(): value for name, value in self.headers.items()},
                        "raw": raw,
                    })
                answer = outer.answers[index]
                delay = answer.get("delayMs", 0)
                if delay and outer._stopping.wait(delay / 1000.0):
                    return
                if "rawBody" in answer:
                    body = answer["rawBody"].encode("utf-8")
                elif "body" in answer:
                    body = json.dumps(answer["body"]).encode("utf-8")
                else:
                    body = b""
                headers = dict(answer.get("headers") or {})
                if "body" in answer and not any(name.lower() == "content-type" for name in headers):
                    headers["Content-Type"] = "application/json"
                try:
                    self.send_response(answer["status"])
                    for name, value in headers.items():
                        self.send_header(name, value)
                    self.send_header("Content-Length", str(len(body)))
                    self.end_headers()
                    self.wfile.write(body)
                except OSError:
                    pass  # the client gave up (a timeout case)

            do_GET = do_POST = do_PUT = do_DELETE = _answer

            def log_message(self, *args: Any) -> None:  # keep test output quiet
                pass

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.server.daemon_threads = True
        self.url = "http://127.0.0.1:%d" % self.server.server_address[1]
        threading.Thread(target=self.server.serve_forever, daemon=True).start()

    def close(self) -> None:
        self._stopping.set()
        self.server.shutdown()
        self.server.server_close()


def closed_url() -> str:
    """An address where nothing listens: a port taken from the system and released at once."""
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        port = sock.getsockname()[1]
    return "http://127.0.0.1:%d" % port


# -- matching ----------------------------------------------------------------------------


def match(expected: Any, actual: Any, where: str = "$") -> List[str]:
    """Subset match with the contract's matchers. Returns the differences (empty when it matches)."""
    if isinstance(expected, str) and expected.startswith("$"):
        if expected == "$any":
            return [] if actual is not _MISSING else ["%s: missing" % where]
        if expected == "$number":
            ok = isinstance(actual, (int, float)) and not isinstance(actual, bool)
            return [] if ok else ["%s: %r is not a number" % (where, _show(actual))]
        if expected.startswith("$regex:"):
            ok = isinstance(actual, str) and re.search(expected[len("$regex:"):], actual) is not None
            return [] if ok else ["%s: %r does not match %s" % (where, _show(actual), expected)]
        raise ValueError("unknown matcher %s at %s" % (expected, where))
    if actual is _MISSING:
        return ["%s: missing" % where]
    if isinstance(expected, dict):
        if not isinstance(actual, dict):
            return ["%s: %r is not an object" % (where, actual)]
        problems: List[str] = []
        for key, value in expected.items():
            problems += match(value, actual.get(key, _MISSING), "%s.%s" % (where, key))
        return problems
    if isinstance(expected, list):
        if not isinstance(actual, list) or len(actual) != len(expected):
            return ["%s: %r is not a list of %d" % (where, actual, len(expected))]
        problems = []
        for i, (want, got) in enumerate(zip(expected, actual)):
            problems += match(want, got, "%s[%d]" % (where, i))
        return problems
    if isinstance(expected, bool) or isinstance(actual, bool):
        return [] if type(expected) is type(actual) and expected == actual else ["%s: %r != %r" % (where, actual, expected)]
    return [] if expected == actual else ["%s: %r != %r" % (where, actual, expected)]


def _show(value: Any) -> Any:
    return "<missing>" if value is _MISSING else value


def lookup(document: Any, dotted: str) -> Any:
    """The value at a dotted path such as ``metadata.tool_name``, or ``_MISSING``."""
    value = document
    for part in dotted.split("."):
        if not isinstance(value, dict) or part not in value:
            return _MISSING
        value = value[part]
    return value


# -- driving the SDK ---------------------------------------------------------------------


class Driver:
    """Maps the contract's neutral step names and arguments onto this SDK."""

    def __init__(self, client: AgentPulse) -> None:
        self.client = client
        self.run = None

    def call(self, name: str, args: Dict[str, Any]) -> Any:
        unknown = set(args) - _STEP_ARGS[name]
        if unknown:
            raise ValueError("contract file error: %s does not take %s" % (name, sorted(unknown)))
        telemetry = {_TELEMETRY[key]: value for key, value in args.items() if key in _TELEMETRY}
        if name == "run.start":
            self.run = self.client.run(trace_id=args.get("traceId"), repository=args.get("repository", ""))
            return None
        if name.startswith("run.") and self.run is None:
            self.run = self.client.run()
        if name == "run.plan":
            return self.run.plan(**telemetry)
        if name == "run.reflect":
            return self.run.reflect(**telemetry)
        if name == "run.complete":
            return self.run.complete(**telemetry)
        if name == "run.retry":
            attempt = telemetry.pop("attempt")
            return self.run.retry(attempt, tool_name=telemetry.pop("tool_name", None), **telemetry)
        if name == "run.needsApproval":
            return self.run.needs_approval(args["what"], **telemetry)
        if name == "run.event":
            return self.run.event(
                args["eventType"], args.get("stepKind"), severity=args.get("severity", ""), payload=args.get("payload"), **telemetry
            )
        if name == "run.tool":
            return self._tool(args, telemetry)
        if name == "publish":
            return self.client.publish(args["event"])
        if name == "traces":
            return self.client.traces(limit=args["limit"]) if "limit" in args else self.client.traces()
        if name == "trace":
            return self.client.trace(args["traceId"])
        if name == "explain":
            return self.client.explain(args["eventId"])
        if name == "notify":
            return self.client.notify(
                args["agentName"],
                args["title"],
                args.get("message", ""),
                email_recipients=args.get("emailRecipients"),
                slack_webhook_urls=args.get("slackWebhookUrls"),
                teams_webhook_urls=args.get("teamsWebhookUrls"),
            )
        raise ValueError("contract file error: unknown step %s" % name)

    def _tool(self, args: Dict[str, Any], telemetry: Dict[str, Any]) -> Any:
        outcome = args.get("outcome", "ok")
        if outcome not in ("ok", "error"):
            raise ValueError("contract file error: outcome must be ok or error")
        tool_name = telemetry.pop("tool_name")
        call = self.run.tool(tool_name, **telemetry)
        try:
            with call:
                if outcome == "error":
                    raise _ToolFailure(args.get("errorMessage", ""))
        except _ToolFailure:
            pass  # the SDK re-raises the agent's own error; the agent would handle it
        return call.answer


class _Records(logging.Handler):
    def __init__(self) -> None:
        super().__init__(level=logging.DEBUG)
        self.lines: List[str] = []

    def emit(self, record: logging.LogRecord) -> None:
        self.lines.append(record.getMessage())


def run_case(test: unittest.TestCase, case: Dict[str, Any], live: bool) -> None:
    """Runs one contract case and checks every expectation in it."""
    options = case.get("client", {})
    unknown = set(options) - _CLIENT_OPTIONS
    test.assertFalse(unknown, "contract file error: unknown client options %s" % sorted(unknown))
    expect = case.get("expect", {})
    raise_errors = bool(options.get("raiseErrors", False))
    test.assertFalse("error" in expect and not raise_errors, "contract file error: expect.error needs raiseErrors")

    server: Optional[FakeServer] = None
    if live:
        test.assertNotIn("server", case, "contract file error: a live case has no server")
        test.assertNotIn("requests", expect, "contract file error: a live case cannot check requests")
        base_url = os.environ[LIVE_URL_ENV]
        key = os.environ.get(LIVE_KEY_ENV) or DEFAULT_LIVE_KEY
    else:
        answers = case["server"]
        key = FAKE_KEY
        if answers == ["closed"]:
            base_url = closed_url()
        else:
            test.assertNotIn("closed", answers, "contract file error: \"closed\" must be the only answer")
            server = FakeServer(answers)
            test.addCleanup(server.close)
            base_url = server.url
    key = options.get("apiKey", key)

    kwargs: Dict[str, Any] = {"agent_name": options.get("agentName", ""), "raise_errors": raise_errors}
    if "source" in options:
        kwargs["source"] = options["source"]
    if "timeoutMs" in options:
        kwargs["timeout"] = options["timeoutMs"] / 1000.0
    client = AgentPulse(base_url, key, **kwargs)

    records = _Records()
    logger = logging.getLogger("agentpulse")
    logger.addHandler(records)
    test.addCleanup(logger.removeHandler, records)

    driver = Driver(client)
    steps = case["steps"]
    result: Any = None
    error: Optional[AgentPulseError] = None
    refused = False
    started = time.monotonic()
    for i, step in enumerate(steps):
        last = i == len(steps) - 1
        try:
            result = driver.call(step["call"], step.get("args", {}))
        except AgentPulseError as err:
            test.assertTrue(raise_errors, "step %d (%s) raised although raiseErrors is false: %s" % (i, step["call"], err))
            if last:
                error = err
        except ValueError as err:
            if not (last and expect.get("refusedLocally")) or str(err).startswith("contract file error"):
                raise
            refused = True
    elapsed_ms = (time.monotonic() - started) * 1000.0

    if expect.get("refusedLocally"):
        test.assertTrue(refused, "the last step was expected to be refused before sending")
    elif "error" in expect:
        test.assertIsNotNone(error, "the last step was expected to fail, but it returned %r" % (result,))
        want = expect["error"]
        if "status" in want:
            test.assertEqual(error.status, want["status"], "error status")
        if "retryAfter" in want:
            test.assertEqual(error.retry_after, want["retryAfter"], "error retryAfter")
        if "messageContains" in want:
            test.assertIn(want["messageContains"], str(error))
        if "message" in want:
            test.assertEqual(match(want["message"], str(error), "error.message"), [])
    else:
        test.assertIsNone(error, "the last step failed: %s" % error)
        test.assertFalse(refused)
        if "result" in expect:
            test.assertEqual(match(expect["result"], result, "result"), [], "result was %r" % (result,))

    if "maxDurationMs" in expect:
        test.assertLessEqual(elapsed_ms, expect["maxDurationMs"], "the case took too long")

    if server is not None and "requests" in expect:
        seen = server.requests
        test.assertEqual(len(seen), len(expect["requests"]), "requests seen: %s" % [(r["method"], r["path"]) for r in seen])
        for i, (want, got) in enumerate(zip(expect["requests"], seen)):
            _check_request(test, i, want, got)

    # The key is never in an error or a log record the SDK writes.
    if error is not None:
        test.assertNotIn(key, str(error))
    for line in records.lines:
        test.assertNotIn(key, line)


def _check_request(test: unittest.TestCase, index: int, want: Dict[str, Any], got: Dict[str, Any]) -> None:
    where = "request %d" % index
    if "method" in want:
        test.assertEqual(got["method"], want["method"], where)
    if "path" in want:
        test.assertEqual(got["path"], want["path"], where)
    for name, value in want.get("headers", {}).items():
        test.assertEqual(match(value, got["headers"].get(name.lower(), _MISSING), "%s header %s" % (where, name)), [])
    body = json.loads(got["raw"]) if got["raw"] else None
    if "json" in want:
        if want["json"] is None:
            test.assertEqual(got["raw"], b"", "%s should have no body" % where)
        else:
            test.assertEqual(match(want["json"], body if body is not None else _MISSING, where + " body"), [], "body was %r" % (body,))
    for dotted in want.get("absent", []):
        test.assertIs(lookup(body, dotted), _MISSING, "%s body should not have %s" % (where, dotted))


# -- one test per case -------------------------------------------------------------------


def contract_files() -> List[str]:
    return sorted(glob.glob(os.path.join(CONTRACT_DIR, "*.json")))


def _slug(text: str) -> str:
    return re.sub(r"[^0-9a-z]+", "_", text.lower()).strip("_")


def _make_test(case: Dict[str, Any], live: bool):
    def test(self: unittest.TestCase) -> None:
        if live and not os.environ.get(LIVE_URL_ENV):
            self.skipTest("set %s (sdk/contract/start-service.sh does) to run the live file" % LIVE_URL_ENV)
        run_case(self, case, live)

    test.__doc__ = case["name"]
    return test


class ContractTests(unittest.TestCase):
    """Every fake-mode case of every contract file, against the fake server."""

    def test_the_contract_folder_has_files(self) -> None:
        self.assertTrue(contract_files(), "no contract files in %s" % CONTRACT_DIR)


class LiveContractTests(unittest.TestCase):
    """Every live-mode case, in file order, against the service at SDK_LIVE_URL."""


def _load() -> None:
    for path in contract_files():
        stem = _slug(os.path.splitext(os.path.basename(path))[0])
        with open(path, encoding="utf-8") as handle:
            document = json.load(handle)
        mode = document.get("mode", "fake")
        if mode not in ("fake", "live"):
            raise ValueError("%s: mode must be fake or live" % path)
        target = LiveContractTests if mode == "live" else ContractTests
        for number, case in enumerate(document["cases"], start=1):
            for step in case["steps"]:
                if step["call"] not in _STEP_ARGS:
                    raise ValueError("%s: unknown step %s" % (path, step["call"]))
            name = ("test_%s_%02d_%s" % (stem, number, _slug(case["name"])))[:72]
            setattr(target, name.rstrip("_"), _make_test(case, mode == "live"))


_load()


if __name__ == "__main__":
    unittest.main()
