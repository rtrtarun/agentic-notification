#!/bin/sh
# backup_postgres.sh: makes one backup of the notification service database (milestone 49g).
#
# The script runs pg_dump in the postgres image (custom format, -Fc), so no local PostgreSQL client is necessary.
# It writes <dir>/attention-<UTC time>.dump and a SHA-256 checksum file next to it, then deletes
# the backups older than BACKUP_KEEP_DAYS. Run it from Git Bash on Windows, or from sh on Linux and macOS.
#
# Backups contain personal data (email addresses, event payloads). Keep BACKUP_DIR on encrypted
# storage, and never commit a backup. See docs/runbook.md, "Restore from backup".
#
# Settings (environment variables):
#   DATABASE_URL           required. The database to back up, for example
#                          postgres://USER:PASSWORD@localhost:5432/attention?sslmode=disable
#                          A localhost or 127.0.0.1 host is changed to host.docker.internal,
#                          because pg_dump runs in a container.
#   BACKUP_DIR             where backups go (default: ./backups, which git ignores).
#   BACKUP_KEEP_DAYS       delete backups older than this many days (default: 14; 0 keeps all).
#   BACKUP_DOCKER_NETWORK  run pg_dump on this Docker network, for example the Compose network
#                          <project>_default with the host "postgres" in DATABASE_URL.
#   PG_IMAGE               the image with pg_dump (default: postgres:16). Its major version
#                          must be the same as, or newer than, the server's.
#
# Example (the Compose database, from the repository root):
#   DATABASE_URL='postgres://attention:attention@localhost:5432/attention?sslmode=disable' \
#     sh scripts/backup_postgres.sh
set -eu

: "${DATABASE_URL:?set DATABASE_URL to the database to back up}"
BACKUP_DIR=${BACKUP_DIR:-./backups}
BACKUP_KEEP_DAYS=${BACKUP_KEEP_DAYS:-14}
PG_IMAGE=${PG_IMAGE:-postgres:16}
BACKUP_DOCKER_NETWORK=${BACKUP_DOCKER_NETWORK:-}

# Git Bash must not rewrite the container paths in the docker arguments.
MSYS_NO_PATHCONV=1
export MSYS_NO_PATHCONV

fail() {
	echo "backup failed: $*" >&2
	exit 1
}

sha256_of() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | cut -d' ' -f1
	else
		shasum -a 256 "$1" | cut -d' ' -f1
	fi
}

case $BACKUP_KEEP_DAYS in
'' | *[!0-9]*) fail "BACKUP_KEEP_DAYS must be a whole number of days" ;;
esac
command -v docker >/dev/null 2>&1 || fail "docker is not on PATH"

# The backup holds personal data: only the owner of the files can read them.
umask 077
mkdir -p "$BACKUP_DIR"

# pg_dump runs in a container, where localhost is the container itself.
PGDUMP_URL=$(printf '%s' "$DATABASE_URL" | sed \
	-e 's#@localhost\([:/?]\)#@host.docker.internal\1#' -e 's#@localhost$#@host.docker.internal#' \
	-e 's#@127\.0\.0\.1\([:/?]\)#@host.docker.internal\1#' -e 's#@127\.0\.0\.1$#@host.docker.internal#' \
	-e 's#//localhost\([:/?]\)#//host.docker.internal\1#' -e 's#//127\.0\.0\.1\([:/?]\)#//host.docker.internal\1#')
export PGDUMP_URL

if [ -n "$BACKUP_DOCKER_NETWORK" ]; then
	network="--network=$BACKUP_DOCKER_NETWORK"
else
	network="--add-host=host.docker.internal:host-gateway"
fi

stamp=$(date -u +%Y%m%dT%H%M%SZ)
name="attention-$stamp.dump"
target="$BACKUP_DIR/$name"
partial="$target.partial"
trap 'rm -f "$partial"' EXIT INT TERM

started=$(date +%s)
echo "backing up to $target"
# The URL goes to the container as an environment variable, so the password is not in the process list.
docker run --rm -e PGDUMP_URL "$network" "$PG_IMAGE" \
	sh -c 'exec pg_dump --format=custom --compress=6 --dbname="$PGDUMP_URL"' >"$partial" ||
	fail "pg_dump failed; no backup was written"
[ -s "$partial" ] || fail "pg_dump wrote an empty file"

# Read the table of contents back, to prove that the archive is complete and readable.
toc=$(docker run --rm -i "$PG_IMAGE" pg_restore --list <"$partial") || fail "the archive cannot be read back"
tables=$(printf '%s\n' "$toc" | grep -c ' TABLE DATA ' || true)

mv "$partial" "$target"
printf '%s  %s\n' "$(sha256_of "$target")" "$name" >"$target.sha256"
finished=$(date +%s)
size=$(wc -c <"$target" | tr -d ' ')
echo "backup done: $target ($size bytes, $tables tables with data, $((finished - started)) s)"
echo "checksum: $target.sha256"

if [ "$BACKUP_KEEP_DAYS" -gt 0 ]; then
	# Only files with this script's names are deleted. -mtime +N means "N+1 or more whole days old".
	find "$BACKUP_DIR" -maxdepth 1 -type f \( -name 'attention-*.dump' -o -name 'attention-*.dump.sha256' \) \
		-mtime +"$((BACKUP_KEEP_DAYS - 1))" -print -exec rm -f {} \; | sed 's/^/deleted old backup: /'
fi
