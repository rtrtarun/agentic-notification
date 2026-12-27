#!/bin/sh
# restore_drill.sh: restores a backup into a new, throwaway PostgreSQL container and proves that
# the Go service runs on it (milestone 49g). It never touches an existing database or container.
#
# Steps, each one timed:
#   1. verify the checksum of the backup;
#   2. start a new postgres container (its name starts with attention-restore-drill-);
#   3. restore the backup with pg_restore, in one transaction;
#   4. build the Go migrate command and the Go service;
#   5. run the migrate command, which must not change the schema;
#   6. start the Go service on the restored database, without Redis and without delivery providers;
#   7. smoke checks: /health, event count, latest event time, a contract subset, sign-in with a
#      test account, and a critical event that is sent inline.
# Then it prints the times, the RTO (all steps together) and the backup time (for the RPO), and removes
# the container. The exit status is 0 only when every check passed.
#
# Usage, from the repository root, in Git Bash or sh (Docker and Go are necessary):
#   sh scripts/restore_drill.sh backups/attention-20261227T020000Z.dump
#
# Settings (environment variables):
#   DRILL_PG_PORT          host port of the drill database (default: 55440).
#   DRILL_SERVICE_PORT     host port of the drill service (default: 18090).
#   DRILL_LOGIN_EMAIL      a test account that is in the backup. With DRILL_LOGIN_PASSWORD, the drill
#   DRILL_LOGIN_PASSWORD   signs in with it. Without them, the sign-in check is skipped (and reported).
#   DRILL_EXPECT_EVENTS    if set, the restored events table must hold exactly this many rows.
#   DRILL_KEEP=1           keep the drill container for inspection (remove it yourself later).
#   PG_IMAGE               the postgres image (default: postgres:16).
set -eu

PG_IMAGE=${PG_IMAGE:-postgres:16}
DRILL_PG_PORT=${DRILL_PG_PORT:-55440}
DRILL_SERVICE_PORT=${DRILL_SERVICE_PORT:-18090}
DRILL_LOGIN_EMAIL=${DRILL_LOGIN_EMAIL:-}
DRILL_LOGIN_PASSWORD=${DRILL_LOGIN_PASSWORD:-}
DRILL_EXPECT_EVENTS=${DRILL_EXPECT_EVENTS:-}
DRILL_KEEP=${DRILL_KEEP:-}

# No docker argument here holds a path (the backup goes through stdin), so Git Bash path rewriting
# stays on: `go build -o` needs it to turn the temporary folder into a Windows path.

backup=${1:-}
[ -n "$backup" ] || {
	echo "usage: sh scripts/restore_drill.sh <backup file made by scripts/backup_postgres.sh>" >&2
	exit 2
}
[ -f "$backup" ] || {
	echo "restore drill: no such file: $backup" >&2
	exit 2
}

repo=$(cd "$(dirname "$0")/.." && pwd)
service_dir="$repo/go-server/notification-service"
work=$(mktemp -d)
container="attention-restore-drill-$(date +%s)"
created=""
service_pid=""
failures=0
skipped=""
timings=""

now_ms() {
	t=$(date +%s%3N 2>/dev/null || true)
	case $t in
	'' | *[!0-9]*) echo $(($(date +%s) * 1000)) ;;
	*) echo "$t" ;;
	esac
}

step_start=0
begin() {
	echo "== $1"
	step_name=$1
	step_start=$(now_ms)
}
end() {
	elapsed=$(($(now_ms) - step_start))
	timings="$timings$(printf '%-34s %8d ms' "$step_name" "$elapsed")
"
}

die() {
	echo "restore drill FAILED: $*" >&2
	if [ -f "$work/service.log" ]; then
		echo "-- last lines of the service log:" >&2
		tail -n 20 "$work/service.log" >&2
	fi
	exit 1
}

check() {
	if [ "$1" = ok ]; then
		echo "   pass: $2"
	else
		echo "   FAIL: $2" >&2
		failures=$((failures + 1))
	fi
}

cleanup() {
	if [ -n "$service_pid" ]; then
		kill "$service_pid" 2>/dev/null || true
		wait "$service_pid" 2>/dev/null || true
	fi
	if [ -n "$created" ]; then
		if [ "$DRILL_KEEP" = 1 ]; then
			echo "kept the drill container $container (remove it with: docker rm -f $container)"
		else
			docker rm -f "$container" >/dev/null 2>&1 || true
		fi
	fi
	rm -rf "$work"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

sha256_of() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | cut -d' ' -f1
	else
		shasum -a 256 "$1" | cut -d' ' -f1
	fi
}

sql() {
	docker exec "$container" psql -h 127.0.0.1 -U attention -d attention -At -v ON_ERROR_STOP=1 -c "$1"
}

schema_fingerprint() {
	# pg_dump 16.10 and later write a random \restrict key into each dump; it is not part of the schema.
	docker exec "$container" pg_dump -h 127.0.0.1 -U attention -d attention --schema-only |
		grep -v -e '^--' -e '^\\restrict' -e '^\\unrestrict' >"$work/schema.sql"
	sha256_of "$work/schema.sql"
}

# http METHOD PATH [extra curl arguments...]: writes the body to $work/body, prints the status code.
http() {
	method=$1
	path=$2
	shift 2
	curl -s -o "$work/body" -w '%{http_code}' --max-time 15 -X "$method" "$@" \
		"http://127.0.0.1:$DRILL_SERVICE_PORT$path" || echo 000
}
body_has() { grep -q -- "$1" "$work/body"; }

for tool in docker go curl openssl; do
	command -v "$tool" >/dev/null 2>&1 || die "$tool is not on PATH"
done
if [ -n "$DRILL_LOGIN_EMAIL" ]; then
	case "$DRILL_LOGIN_EMAIL$DRILL_LOGIN_PASSWORD" in
	*'"'* | *'\'*) die "DRILL_LOGIN_EMAIL and DRILL_LOGIN_PASSWORD must not contain \" or \\" ;;
	esac
fi

drill_started=$(now_ms)

# 1. Checksum.
begin "1 verify checksum"
if [ -f "$backup.sha256" ]; then
	want=$(cut -d' ' -f1 <"$backup.sha256")
	[ "$(sha256_of "$backup")" = "$want" ] || die "the checksum does not match $backup.sha256"
	echo "   checksum matches"
else
	echo "   no $backup.sha256 next to the backup; the checksum is not verified"
	skipped="$skipped checksum"
fi
backup_time=$(docker run --rm -i "$PG_IMAGE" pg_restore --list <"$backup" |
	sed -n 's/^;[[:space:]]*Archive created at //p') || die "the backup cannot be read"
end

# 2. A new container. Its password exists only for this drill.
begin "2 start new postgres container"
db_password=$(openssl rand -hex 16)
POSTGRES_PASSWORD=$db_password
export POSTGRES_PASSWORD
docker run -d --name "$container" --label attention.restore-drill=1 \
	-e POSTGRES_DB=attention -e POSTGRES_USER=attention -e POSTGRES_PASSWORD \
	-p "127.0.0.1:$DRILL_PG_PORT:5432" "$PG_IMAGE" >/dev/null || die "cannot start the drill container"
created=1
# A TCP check, because during initialisation the server listens on its socket only.
tries=0
until docker exec "$container" pg_isready -h 127.0.0.1 -U attention -d attention >/dev/null 2>&1; do
	tries=$((tries + 1))
	[ "$tries" -lt 120 ] || die "the drill database did not start in 60 s"
	sleep 0.5
done
end

# 3. Restore in one transaction: a failure leaves an empty database, not a partial one.
begin "3 pg_restore"
docker exec -i "$container" pg_restore -h 127.0.0.1 -U attention -d attention \
	--no-owner --no-acl --single-transaction --exit-on-error <"$backup" || die "pg_restore failed"
end

# 4. Build once, so the next steps measure the commands, not the compiler.
begin "4 build migrate and service"
exe=$(cd "$service_dir" && go env GOEXE)
(cd "$service_dir" && go build -o "$work/migrate$exe" ./cmd/migrate &&
	go build -o "$work/notification-service$exe" ./cmd/notification-service) || die "go build failed"
end

database_url="postgres://attention:$db_password@127.0.0.1:$DRILL_PG_PORT/attention?sslmode=disable"

# 5. The restored schema is current, so the migration must change nothing.
begin "5 migrate (must be a no-op)"
before=$(schema_fingerprint)
DATABASE_URL=$database_url "$work/migrate$exe" || die "migrate failed on the restored database"
after=$(schema_fingerprint)
if [ "$before" = "$after" ]; then check ok "migrate changed nothing"; else check fail "migrate changed the schema (restore from a backup of an older release?)"; fi
end

# 6. The service. Every provider, Redis and model setting is removed, so the drill sends nothing to
# people and keeps restored queue rows where they are (no dispatcher). Retention is off, so the
# drill does not delete restored rows. The keys are random and exist only for this drill.
begin "6 start service"
api_key=$(openssl rand -hex 16)
webhook_secret=$(openssl rand -hex 16)
(
	cd "$service_dir"
	for name in REDIS_URL SMTP_HOST SMTP_PORT SMTP_USERNAME SMTP_PASSWORD SMTP_SENDER SMTP_REQUIRE_STARTTLS \
		SLACK_WEBHOOK_URL SLACK_BOT_TOKEN SLACK_API_URL TEAMS_WEBHOOK_URL NOVU_API_KEY NOVU_API_URL NOVU_WORKFLOW_ID \
		SMS_GATEWAY SMS_HTTP_URL SMS_HTTP_BODY SMS_HTTP_HEADERS SMS_RECIPIENTS \
		AWS_ACCESS_KEY_ID AWS_SECRET_ACCESS_KEY AWS_SESSION_TOKEN AWS_REGION \
		ATTENTION_PROVIDER ANTHROPIC_API_KEY OLLAMA_URL OLLAMA_MODEL DEFAULT_NOTIFY_EMAIL \
		OTEL_EXPORTER_OTLP_ENDPOINT OTEL_EXPORTER_OTLP_HEADERS \
		OIDC_ISSUER OIDC_CLIENT_ID OIDC_CLIENT_SECRET ENTRA_TENANT_ID \
		AUTH_BOOTSTRAP_EMAIL AUTH_BOOTSTRAP_PASSWORD ACTIONS_SIGNING_SECRET ACTIONS_CALLBACK_SECRET ACTIONS_PUBLIC_BASE_URL \
		NOTIFY_STANDARD_CHANNELS NOTIFY_BACKGROUND_CHANNELS NOTIFY_DIGEST_CHANNELS ALLOW_UNAUTHENTICATED_API ALLOW_UNSIGNED_WEBHOOKS; do
		unset "$name"
	done
	PORT=$DRILL_SERVICE_PORT DATABASE_URL=$database_url API_KEY=$api_key GITHUB_WEBHOOK_SECRET=$webhook_secret \
		RULES_PATH=config/rules.yaml DISPATCHER_ENABLED=false EVENT_RETENTION=0 ATTENTION_CLASSIFY=false \
		exec "$work/notification-service$exe"
) >"$work/service.log" 2>&1 &
service_pid=$!
tries=0
until curl -s -o /dev/null --max-time 2 "http://127.0.0.1:$DRILL_SERVICE_PORT/health"; do
	kill -0 "$service_pid" 2>/dev/null || die "the service stopped during start-up"
	tries=$((tries + 1))
	[ "$tries" -lt 120 ] || die "the service did not answer /health in 60 s"
	sleep 0.5
done
end

# 7. Smoke checks.
begin "7 smoke checks"
events_before=$(sql "SELECT count(*) FROM events")
latest_event=$(sql "SELECT COALESCE(to_char(max(created_at) AT TIME ZONE 'UTC', 'YYYY-MM-DD\"T\"HH24:MI:SS\"Z\"'), 'none') FROM events")
latest_console_id=$(sql "SELECT id FROM events WHERE tenant_id = 'default' ORDER BY created_at DESC, id DESC LIMIT 1")
users=$(sql "SELECT count(*) FROM users")
echo "   restored: $events_before events (latest $latest_event), $users accounts"
if [ -n "$DRILL_EXPECT_EVENTS" ]; then
	if [ "$events_before" = "$DRILL_EXPECT_EVENTS" ]; then check ok "event count is $DRILL_EXPECT_EVENTS"; else check fail "event count is $events_before, expected $DRILL_EXPECT_EVENTS"; fi
fi

code=$(http GET /health)
if [ "$code" = 200 ] && body_has '"status":"ok"'; then check ok "GET /health is 200 and ok"; else check fail "GET /health answered $code"; fi

code=$(http GET /events)
if [ "$code" = 401 ]; then check ok "GET /events without a key is 401 (contract 06)"; else check fail "GET /events without a key answered $code"; fi

code=$(http GET '/events?limit=1' -H "X-API-Key: $api_key")
if [ "$code" != 200 ]; then
	check fail "GET /events answered $code"
elif [ -z "$latest_console_id" ] || body_has "\"id\":\"$latest_console_id\""; then
	check ok "GET /events is 200 and shows the latest restored event (contract 06)"
else
	check fail "GET /events does not show the latest restored event $latest_console_id"
fi

run=$(date +%s)
# Signs a GitHub webhook body with the drill's secret, as GitHub does.
webhook() {
	signature=$(printf '%s' "$3" | openssl dgst -sha256 -hmac "$webhook_secret" | sed 's/^.*= *//')
	http POST /webhooks/github -H "Content-Type: application/json" -H "X-GitHub-Event: $1" \
		-H "X-GitHub-Delivery: $2" -H "X-Hub-Signature-256: sha256=$signature" --data-binary "$3"
}

issue='{"action":"opened","issue":{"number":7},"repository":{"full_name":"drill/restore"}}'
code=$(webhook issues "drill-$run-issue" "$issue")
if [ "$code" = 202 ] && body_has '"status":"accepted"'; then check ok "a signed webhook is accepted (contract 05)"; else check fail "a signed webhook answered $code"; fi
code=$(webhook issues "drill-$run-issue" "$issue")
if [ "$code" = 200 ] && body_has '"status":"duplicate"'; then check ok "the same delivery id again is a duplicate (contract 05)"; else check fail "a redelivery answered $code"; fi

code=$(http POST /webhooks/github -H "X-GitHub-Event: issues" -H "X-GitHub-Delivery: drill-$run-unsigned" --data-binary "$issue")
if [ "$code" = 401 ]; then check ok "an unsigned webhook is 401 (contract 02)"; else check fail "an unsigned webhook answered $code"; fi

# The critical path: a critical event on the restored database is sent inline, not queued.
advisory='{"action":"published","repository":{"full_name":"drill/restore"}}'
code=$(webhook security_advisory "drill-$run-critical" "$advisory")
if [ "$code" = 202 ] && body_has '"attentionClass":"critical"' && body_has '"status":"sent"'; then
	check ok "a critical event is critical and sent inline (contract 03)"
else
	check fail "a critical event answered $code: $(cat "$work/body")"
fi

events_after=$(sql "SELECT count(*) FROM events")
if [ "$events_after" = $((events_before + 2)) ]; then check ok "the two new events are stored ($events_before -> $events_after)"; else check fail "events went from $events_before to $events_after, expected +2"; fi

if [ -n "$DRILL_LOGIN_EMAIL" ] && [ -n "$DRILL_LOGIN_PASSWORD" ]; then
	# The body goes through stdin, so the password is not in the process list.
	code=$(printf '{"email":"%s","password":"%s"}' "$DRILL_LOGIN_EMAIL" "$DRILL_LOGIN_PASSWORD" |
		http POST /api/auth/login -H "Content-Type: application/json" --data-binary @-)
	if [ "$code" = 200 ] && body_has '"csrfToken"'; then check ok "the test account signs in (contract 10)"; else check fail "sign-in answered $code"; fi
else
	echo "   skip: sign-in (set DRILL_LOGIN_EMAIL and DRILL_LOGIN_PASSWORD to an account in the backup)"
	skipped="$skipped sign-in"
fi
end

total=$(($(now_ms) - drill_started))
echo
echo "Restore drill of $(basename "$backup")"
printf '%s' "$timings"
printf '%-34s %8d ms\n' "RTO (all steps)" "$total"
echo "Backup created at: ${backup_time:-unknown} (RPO: data written after this time is lost)"
echo "Latest restored event: $latest_event"
[ -z "$skipped" ] || echo "Skipped:$skipped"
if [ "$failures" -gt 0 ]; then
	echo "RESULT: FAILED ($failures checks)"
	exit 1
fi
echo "RESULT: PASSED"
