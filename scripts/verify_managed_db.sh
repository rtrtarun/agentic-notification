#!/bin/sh
# verify_managed_db.sh: runs the PostgreSQL and Redis tests of both services against managed
# services (milestone 49a). The person who has the credentials runs it.
#
# WARNING: the tests delete and change rows, and they create and drop databases. Use a separate
# project or branch that holds no real data. Never use the production database.
#
# Steps:
#   1. check the addresses (the script stops at the production host);
#   2. run the Go integration suite, one package at a time;
#   3. run the Go contract suite, with a new database for each contract file;
#   4. run the Java tests in the Maven container, against the schema that Go made.
#
# Usage, from the repository root, in Git Bash or sh (Go is necessary; Docker for the Java tests):
#   PRODUCTION_DATABASE_HOST=<host> LIVE_DATABASE_URL=<url> LIVE_REDIS_URL=<url> \
#     sh scripts/verify_managed_db.sh
#
# Settings (environment variables). The script never prints a URL.
#   LIVE_DATABASE_URL         required. postgres://USER:PASSWORD@HOST/DATABASE?sslmode=verify-full
#                             Give only sslmode in the query. The role needs CREATEDB.
#   PRODUCTION_DATABASE_HOST  required. The host of the production database, or "none" if there is
#                             no production database. The pooled and the direct host of one Neon
#                             endpoint count as the same host.
#   LIVE_POOLED=1             the URL goes through a transaction pooler. The script then adds
#                             binary_parameters=yes for Go and prepareThreshold=0 for Java.
#   LIVE_REDIS_URL            optional. rediss://USER:PASSWORD@HOST:PORT. Without it, the Redis
#                             tests are skipped.
#   PRODUCTION_REDIS_HOST     optional. The script stops if LIVE_REDIS_URL has this host.
#   SKIP_JAVA=1               do not run the Java tests.
#   MIGRATION_LOCK_ROWS       optional, for example 1000000,5000000,10000000. It also runs the
#                             lock-time test. It writes that many rows.
#   LIVE_CHECK_ONLY=1         stop after step 1.
set -eu

fail() {
	echo "verify_managed_db: $*" >&2
	exit 1
}

# host_of prints the host of a URL, in lower case, without the port and without a final dot.
host_of() {
	rest=${1#*://}
	rest=${rest%%/*}
	rest=${rest%%\?*}
	rest=${rest##*@}
	case $rest in
	\[*) rest=${rest#\[} && rest=${rest%%\]*} ;;
	*) rest=${rest%%:*} ;;
	esac
	rest=${rest%.}
	printf '%s' "$rest" | tr '[:upper:]' '[:lower:]'
}

# endpoint_of removes the "-pooler" suffix of the first label: Neon's pooled and direct hosts
# reach the same database.
endpoint_of() {
	printf '%s' "$1" | sed 's/^\([^.]*\)-pooler\./\1./'
}

[ -n "${LIVE_DATABASE_URL:-}" ] || fail "set LIVE_DATABASE_URL to a disposable database"
[ -n "${PRODUCTION_DATABASE_HOST:-}" ] || fail "set PRODUCTION_DATABASE_HOST (\"none\" if there is no production database)"

case $LIVE_DATABASE_URL in
postgres://* | postgresql://*) ;;
*) fail "LIVE_DATABASE_URL must be a postgres:// URL" ;;
esac
case $LIVE_DATABASE_URL in
*host=* | *hostaddr=*) fail "LIVE_DATABASE_URL must not set host or hostaddr in the query: they replace the host" ;;
esac

database_host=$(host_of "$LIVE_DATABASE_URL")
[ -n "$database_host" ] || fail "LIVE_DATABASE_URL has no host"
case $database_host in
*,*) fail "LIVE_DATABASE_URL must have one host" ;;
esac

production_host=$(printf '%s' "$PRODUCTION_DATABASE_HOST" | tr '[:upper:]' '[:lower:]')
case $production_host in
*://*) production_host=$(host_of "$production_host") ;;
*) production_host=$(host_of "x://$production_host") ;;
esac
if [ "$(endpoint_of "$database_host")" = "$(endpoint_of "$production_host")" ]; then
	fail "refused: LIVE_DATABASE_URL points at the production host"
fi

case $database_host in
localhost | 127.0.0.1 | ::1) ;;
*)
	case $LIVE_DATABASE_URL in
	*sslmode=verify-full*) ;;
	*) fail "LIVE_DATABASE_URL must have sslmode=verify-full" ;;
	esac
	;;
esac

if [ -n "${LIVE_REDIS_URL:-}" ]; then
	case $LIVE_REDIS_URL in
	redis://* | rediss://*) ;;
	*) fail "LIVE_REDIS_URL must be a redis:// or rediss:// URL" ;;
	esac
	redis_host=$(host_of "$LIVE_REDIS_URL")
	if [ -n "${PRODUCTION_REDIS_HOST:-}" ] && [ "$redis_host" = "$(host_of "x://$PRODUCTION_REDIS_HOST")" ]; then
		fail "refused: LIVE_REDIS_URL points at the production host"
	fi
	case $redis_host in
	localhost | 127.0.0.1 | ::1) ;;
	*)
		case $LIVE_REDIS_URL in
		rediss://*) ;;
		*) fail "LIVE_REDIS_URL must use rediss:// (TLS) for a remote host" ;;
		esac
		;;
	esac
fi

echo "database host: $database_host (pooled: ${LIVE_POOLED:-0})"
[ -z "${LIVE_REDIS_URL:-}" ] || echo "redis host: $(host_of "$LIVE_REDIS_URL")"
[ "${LIVE_CHECK_ONLY:-}" != 1 ] || exit 0

# add_parameter prints the URL $1 with the query parameter $2.
add_parameter() {
	case $1 in
	*\?*) printf '%s&%s' "$1" "$2" ;;
	*) printf '%s?%s' "$1" "$2" ;;
	esac
}

go_url=$LIVE_DATABASE_URL
java_url=$LIVE_DATABASE_URL
if [ "${LIVE_POOLED:-}" = 1 ]; then
	go_url=$(add_parameter "$go_url" binary_parameters=yes)
	java_url=$(add_parameter "$java_url" prepareThreshold=0)
fi
# The Java driver looks for ~/.postgresql/root.crt. Give it the public certificates of the container.
case $java_url in
*sslmode=verify-full*) java_url=$(add_parameter "$java_url" sslrootcert=/etc/ssl/certs/ca-certificates.crt) ;;
esac

repo=$(cd "$(dirname "$0")/.." && pwd)
cd "$repo/go-server/notification-service"

export TEST_DATABASE_URL="$go_url"
export TEST_REDIS_URL="${LIVE_REDIS_URL:-}"
failed=""

echo "== Go integration suite"
go test -count=1 -p 1 -timeout 3h -tags integration ./... || failed="$failed go-integration"

echo "== Go contract suite on PostgreSQL"
CONTRACT_ON_DATABASE=1 go test -count=1 -timeout 30m -run 'TestContract$' ./pkg/server || failed="$failed go-contract"

if [ "${SKIP_JAVA:-}" != 1 ]; then
	echo "== Java tests"
	mount=$(cd "$repo" && { pwd -W 2>/dev/null || pwd; })
	# Docker takes each value from the environment (-e NAME), so no URL is in an argument list.
	TEST_DATABASE_URL="$java_url" MSYS_NO_PATHCONV=1 docker run --rm \
		--add-host host.docker.internal:host-gateway \
		-e TEST_DATABASE_URL -e TEST_REDIS_URL \
		-v "$mount:/app" -v m2cache:/root/.m2 -w /app/java-server/notification-service \
		maven:3.9-eclipse-temurin-17 mvn -q clean verify || failed="$failed java"
fi

[ -z "$failed" ] || fail "failed:$failed"
echo "verify_managed_db: all checks passed"
