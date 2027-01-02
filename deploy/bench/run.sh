#!/usr/bin/env bash
# One command for the benchmark of milestone 48a.
#
#   deploy/bench/run.sh [-r REPLICAS] [-j] [-- loadgen run flags]
#
#   -r 1|3   number of Go replicas (default 1)
#   -j       also start one Java replica
#
# The JSON report goes to deploy/bench/out/report-<time>.json. Local targets only.
set -euo pipefail
cd "$(dirname "$0")"
export MSYS_NO_PATHCONV=1

replicas=1
java=0
while getopts "r:j" opt; do
  case "$opt" in
    r) replicas="$OPTARG" ;;
    j) java=1 ;;
    *) exit 2 ;;
  esac
done
shift $((OPTIND - 1))
[ "${1:-}" = "--" ] && shift

compose=(docker compose -f docker-compose.bench.yml)
profiles=()
targets="http://go-1:8080"
if [ "$replicas" = "3" ]; then
  profiles+=(--profile replicas3)
  targets="http://go-1:8080,http://go-2:8080,http://go-3:8080"
elif [ "$replicas" != "1" ]; then
  echo "run.sh: -r must be 1 or 3" >&2
  exit 2
fi
if [ "$java" = "1" ]; then
  profiles+=(--profile java)
  targets="$targets,http://java-1:8080"
fi

mkdir -p out
"${compose[@]}" "${profiles[@]}" up -d --build
trap '"${compose[@]}" "${profiles[@]}" down -v' EXIT

# Wait for the schema, then turn on the statement statistics and reset them.
until "${compose[@]}" exec -T postgres psql -U attention -d attention -tAc "select 1 from delivery_jobs limit 1" >/dev/null 2>&1; do
  sleep 2
done
"${compose[@]}" exec -T postgres psql -U attention -d attention -c "CREATE EXTENSION IF NOT EXISTS pg_stat_statements" -c "SELECT pg_stat_statements_reset()" >/dev/null

report="out/report-$(date +%Y%m%d-%H%M%S).json"
"${compose[@]}" --profile tools run --rm loadgen run -targets "$targets" "$@" | tee "$report"
echo "report: deploy/bench/$report" >&2
