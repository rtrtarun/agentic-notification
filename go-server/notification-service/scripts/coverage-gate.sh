#!/usr/bin/env bash
# Show the coverage of each Go package and apply the per-package gate.
#
# Usage: coverage-gate.sh <test.log> <coverage-exceptions.txt>
#
# <test.log> is the output of `go test -coverprofile=... ./...`.
# The script writes a Markdown table to standard output. In GitHub Actions, it also writes
# the table to the job summary. The script fails if a package is below the minimum and is
# not on the exception list. Each exception must have a reason.
set -euo pipefail

readonly MINIMUM=80
readonly MODULE="github.com/agentpulse/notification-service/"

if [ "$#" -ne 2 ]; then
  echo "usage: $0 <test.log> <coverage-exceptions.txt>" >&2
  exit 2
fi
for file in "$1" "$2"; do
  if [ ! -r "$file" ]; then
    echo "cannot read $file" >&2
    exit 2
  fi
done

report=$(mktemp)
trap 'rm -f "$report"' EXIT

status=0
awk -v minimum="$MINIMUM" -v module="$MODULE" '
  { sub(/\r$/, "") }

  # First file: the exception list. Each line is "<package> <reason>".
  FILENAME == ARGV[1] {
    if ($0 ~ /^[ \t]*(#|$)/) next
    name = $1
    reason = $0
    sub(/^[ \t]*[^ \t]+[ \t]*/, "", reason)
    if (reason == "") problems[++count] = "the exception for `" name "` has no reason"
    exception[name] = reason
    listed[++total] = name
    next
  }

  # Second file: the test log. Only package result lines count.
  /coverage: [0-9.]+% of statements/ {
    name = ""
    for (i = 1; i <= NF; i++) if (index($i, module) == 1) name = substr($i, length(module) + 1)
    if (name == "") next
    match($0, /coverage: [0-9.]+%/)
    percent = substr($0, RSTART + 10, RLENGTH - 11)
    if (!(name in seen)) order[++packages] = name
    seen[name] = percent
  }

  END {
    print "### Go coverage for each package"
    print ""
    print "Minimum: " minimum " percent."
    print ""
    print "| Package | Coverage | Result |"
    print "|---|---|---|"
    for (i = 1; i <= packages; i++) {
      name = order[i]
      percent = seen[name]
      if (percent + 0 >= minimum) {
        result = (name in exception) ? "pass (remove the exception)" : "pass"
      } else if (name in exception) {
        result = "exception: " exception[name]
      } else {
        result = "**fail**"
        problems[++count] = "`" name "` has " percent " percent coverage"
      }
      print "| `" name "` | " percent "% | " result " |"
    }
    if (packages == 0) problems[++count] = "the test log has no coverage lines"
    for (i = 1; i <= total; i++)
      if (!(listed[i] in seen)) problems[++count] = "the exception for `" listed[i] "` matches no package"
    if (count > 0) {
      print ""
      print "Problems:"
      print ""
      for (i = 1; i <= count; i++) print "- " problems[i]
      exit 1
    }
  }
' "$2" "$1" > "$report" || status=$?

cat "$report"
if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
  cat "$report" >> "$GITHUB_STEP_SUMMARY"
fi
exit "$status"
