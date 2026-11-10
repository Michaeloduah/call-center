#!/usr/bin/env bash
# Restore drill: proves a backup can actually be restored. Dumps SOURCE_DB, restores it into a
# scratch database, compares row counts of every table, checks the migration version, then drops
# the scratch database. Never touches SOURCE_DB (read-only dump).
#
# Dev stack:   deploy/scripts/restore-drill.sh
# Elsewhere:   PG_CONTAINER=... PG_USER=... SOURCE_DB=... deploy/scripts/restore-drill.sh
set -euo pipefail

PG_CONTAINER="${PG_CONTAINER:-callcenter-postgres-1}"
PG_USER="${PG_USER:-callcenter}"
SOURCE_DB="${SOURCE_DB:-callcenter}"
DRILL_DB="${DRILL_DB:-${SOURCE_DB}_restore_drill}"

psql_in() { docker exec -i "$PG_CONTAINER" psql -U "$PG_USER" -v ON_ERROR_STOP=1 -qAt "$@"; }

[[ "$DRILL_DB" != "$SOURCE_DB" ]] || { echo "refusing: DRILL_DB equals SOURCE_DB" >&2; exit 2; }

cleanup() { psql_in -d postgres -c "DROP DATABASE IF EXISTS \"$DRILL_DB\" WITH (FORCE)" >/dev/null || true; }
trap cleanup EXIT
cleanup

echo "1/4 dump $SOURCE_DB"
docker exec "$PG_CONTAINER" pg_dump -U "$PG_USER" -Fc -f /tmp/restore-drill.dump "$SOURCE_DB"

echo "2/4 restore into $DRILL_DB"
psql_in -d postgres -c "CREATE DATABASE \"$DRILL_DB\""
# --no-owner/--no-privileges: the drill proves the data, not the production role setup.
docker exec "$PG_CONTAINER" pg_restore -U "$PG_USER" -d "$DRILL_DB" --no-owner --no-privileges /tmp/restore-drill.dump
docker exec "$PG_CONTAINER" rm -f /tmp/restore-drill.dump

echo "3/4 compare row counts"
tables=$(psql_in -d "$SOURCE_DB" -c "SELECT tablename FROM pg_tables WHERE schemaname = 'public' ORDER BY 1")
status=0
checked=0
for t in $tables; do
  a=$(psql_in -d "$SOURCE_DB" -c "SELECT count(*) FROM \"$t\"")
  b=$(psql_in -d "$DRILL_DB" -c "SELECT count(*) FROM \"$t\"")
  checked=$((checked + 1))
  if [[ "$a" != "$b" ]]; then echo "  MISMATCH $t: source=$a restored=$b"; status=1; fi
done
echo "  compared $checked tables"

echo "4/4 migration version"
va=$(psql_in -d "$SOURCE_DB" -c "SELECT max(version_id) FROM goose_db_version WHERE is_applied")
vb=$(psql_in -d "$DRILL_DB" -c "SELECT max(version_id) FROM goose_db_version WHERE is_applied")
echo "  source=$va restored=$vb"
[[ "$va" == "$vb" ]] || status=1

if [[ $status -eq 0 ]]; then echo "RESTORE DRILL PASSED"; else echo "RESTORE DRILL FAILED" >&2; fi
exit $status
