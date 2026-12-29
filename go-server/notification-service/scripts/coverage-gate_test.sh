#!/usr/bin/env bash
# Tests for coverage-gate.sh. The tests use a sample test log, so they need no Go and no database.
#
# Usage: bash scripts/coverage-gate_test.sh
set -euo pipefail

gate="$(dirname "$0")/coverage-gate.sh"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
unset GITHUB_STEP_SUMMARY

m=github.com/agentpulse/notification-service
failures=0

# log writes a sample test log. Its arguments are "<package> <percent>" pairs.
log() {
  : > "$work/test.log"
  while [ "$#" -gt 0 ]; do
    printf 'ok  \t%s/%s\t1.0s\tcoverage: %s%% of statements\n' "$m" "$1" "$2" >> "$work/test.log"
    shift 2
  done
}

# expect runs the gate. Its arguments are the test name, the exit code and a text in the output.
expect() {
  local code=0 out
  out=$(bash "$gate" "$work/test.log" "$work/exceptions.txt" 2>&1) || code=$?
  if [ "$code" -ne "$2" ] || ! grep -qF -- "$3" <<< "$out"; then
    echo "FAIL: $1 (exit $code, want $2, want text: $3)"
    echo "$out"
    failures=$((failures + 1))
  else
    echo "ok: $1"
  fi
}

: > "$work/exceptions.txt"
log pkg/a 80.0 pkg/b 100.0
expect "a package at the minimum passes" 0 '| `pkg/a` | 80.0% | pass |'

log pkg/a 79.9
expect "a package below the minimum fails" 1 '`pkg/a` has 79.9 percent coverage'

printf 'cmd/x the entry point only wires parts\n' > "$work/exceptions.txt"
log cmd/x 0.0
printf '\t%s/cmd/x\t\tcoverage: 0.0%% of statements\n' "$m" > "$work/test.log"
expect "a listed package without tests passes and shows its reason" 0 'exception: the entry point only wires parts'

printf 'cmd/x\n' > "$work/exceptions.txt"
expect "an exception without a reason fails" 1 'has no reason'

printf '# comment\r\n\r\ncmd/x reason\r\ncmd/gone reason\r\n' > "$work/exceptions.txt"
expect "an exception for an unknown package fails" 1 'the exception for `cmd/gone` matches no package'

printf 'pkg/a reason\n' > "$work/exceptions.txt"
log pkg/a 90.0
expect "an exception that is not necessary is reported" 0 'pass (remove the exception)'

: > "$work/exceptions.txt"
printf 'ok  \t%s/pkg/a\t(cached)\tcoverage: 50.0%% of statements\nsome test output coverage: 99%% of statements\n' "$m" > "$work/test.log"
expect "a cached result counts and other output does not" 1 '`pkg/a` has 50.0 percent coverage'

printf 'FAIL\n' > "$work/test.log"
expect "a log without coverage lines fails" 1 'no coverage lines'

log pkg/a 90.0
GITHUB_STEP_SUMMARY="$work/summary.md" bash "$gate" "$work/test.log" "$work/exceptions.txt" > /dev/null
if grep -qF '| `pkg/a` | 90.0% | pass |' "$work/summary.md"; then
  echo "ok: the table goes to the job summary"
else
  echo "FAIL: the table goes to the job summary"
  failures=$((failures + 1))
fi

[ "$failures" -eq 0 ]
