#!/usr/bin/env bash
# Starts the real Go notification service for the SDK live run, runs one command against it,
# then stops the service.
#
#   sdk/contract/start-service.sh <command> [arguments...]
#
# The script:
#   1. builds go-server/notification-service/cmd/notification-service into a temporary folder;
#   2. starts it in memory (no DATABASE_URL) on a free local port, with API_KEY=sdk-live-key and
#      the rules in sdk/contract/live-rules.yaml;
#   3. waits for GET /health, for at most SDK_LIVE_START_SECONDS (default 60);
#   4. runs the command with SDK_LIVE_URL and SDK_LIVE_KEY set;
#   5. stops the service. If a step fails, it prints the service log.
#
# The service gets a clean environment, so a DATABASE_URL or a provider setting in the caller's
# shell has no effect. The script needs bash, Go and curl. It never prints the API key.
set -euo pipefail

if [ "$#" -eq 0 ]; then
  echo "usage: $0 <command> [arguments...]" >&2
  exit 2
fi

readonly live_key="sdk-live-key"
readonly start_seconds="${SDK_LIVE_START_SECONDS:-60}"
readonly first_port=20000
readonly port_range=20000
readonly port_attempts=50

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
service_dir="$(cd "$here/../../go-server/notification-service" && pwd)"
work="$(mktemp -d)"
binary="$work/notification-service$(cd "$service_dir" && go env GOEXE)"
log="$work/service.log"
pid=""

print_log() {
  echo "---- notification service log ----" >&2
  cat "$log" >&2 || true
  echo "---- end of log ----" >&2
}

cleanup() {
  if [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null; then
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  fi
  rm -rf "$work"
}
trap cleanup EXIT

# free_port prints a local port that nothing answers on. The check and the start are not one
# step, so a port can be taken in between; the wait below then fails with the service log.
free_port() {
  local port
  for _ in $(seq 1 "$port_attempts"); do
    port=$((first_port + RANDOM % port_range))
    if ! (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null; then
      echo "$port"
      return 0
    fi
  done
  return 1
}

echo "Building the notification service..." >&2
(cd "$service_dir" && go build -o "$binary" ./cmd/notification-service)

port="$(free_port)" || { echo "no free local port found" >&2; exit 1; }
base_url="http://127.0.0.1:$port"

service_env=(
  "PATH=$PATH"
  "HOME=${HOME:-$work}"
  "PORT=$port"
  "API_KEY=$live_key"
  "RULES_PATH=$here/live-rules.yaml"
  "ATTENTION_CLASSIFY=false"
  "ATTENTION_BUDGET_PER_HOUR=0"
)
# Windows needs these for networking and temporary files.
for name in SYSTEMROOT SystemRoot WINDIR TEMP TMP; do
  if [ -n "${!name:-}" ]; then
    service_env+=("$name=${!name}")
  fi
done

echo "Starting the notification service on $base_url..." >&2
env -i "${service_env[@]}" "$binary" >"$log" 2>&1 &
pid=$!

deadline=$((SECONDS + start_seconds))
until curl -fsS -o /dev/null "$base_url/health" 2>/dev/null; do
  if ! kill -0 "$pid" 2>/dev/null; then
    echo "the notification service stopped before it was ready" >&2
    print_log
    exit 1
  fi
  if [ "$SECONDS" -ge "$deadline" ]; then
    echo "the notification service was not ready within $start_seconds seconds" >&2
    print_log
    exit 1
  fi
  sleep 0.2
done
echo "The notification service is ready." >&2

status=0
SDK_LIVE_URL="$base_url" SDK_LIVE_KEY="$live_key" "$@" || status=$?
if [ "$status" -ne 0 ]; then
  print_log
fi
exit "$status"
