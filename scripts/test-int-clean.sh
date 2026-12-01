#!/usr/bin/env bash
# test-int-clean.sh — runs the integration suite twice on a fresh database and
# fails if anything is left behind (scratch schemas it_*/ws_it*, or tables in public).
#
# Needs PROJECTLENS_DATABASE_URL (default: the Makefile's local URL) pointing at a
# server where the role can CREATE DATABASE. The suite runs against a throwaway
# database, dropped on exit, so the dev database is never touched.

set -euo pipefail

REPO_DIR="$(cd "$(dirname "$0")/.." && pwd)"
cd "$REPO_DIR"

ADMIN_URL="${PROJECTLENS_DATABASE_URL:-postgres://projectlens:projectlens@localhost:5433/projectlens?sslmode=disable}"
DB_NAME="projectlens_it_$$"

# Swap the database name in the URL: keep scheme/host, replace the path, keep the query.
BASE="${ADMIN_URL%%\?*}"
QUERY=""
[[ "$ADMIN_URL" == *\?* ]] && QUERY="?${ADMIN_URL#*\?}"
FRESH_URL="${BASE%/*}/${DB_NAME}${QUERY}"

cleanup() {
  psql -X "$ADMIN_URL" -qc "DROP DATABASE IF EXISTS \"$DB_NAME\" WITH (FORCE)" >/dev/null 2>&1 || true
}
trap cleanup EXIT

psql -X "$ADMIN_URL" -v ON_ERROR_STOP=1 -qc "CREATE DATABASE \"$DB_NAME\""

for run in 1 2; do
  echo "== integration run $run/2 on $DB_NAME =="
  # Environment beats the Makefile's `?=` default, so the suite hits the fresh database.
  PROJECTLENS_DATABASE_URL="$FRESH_URL" make test-int
done

echo "== leftover check =="
LEFT="$(psql -X "$FRESH_URL" -v ON_ERROR_STOP=1 -Atc "
  SELECT 'schema ' || nspname FROM pg_namespace
   WHERE nspname NOT LIKE 'pg\_%' AND nspname NOT IN ('public','information_schema')
  UNION ALL
  SELECT 'public table ' || table_name FROM information_schema.tables
   WHERE table_schema = 'public'
  ORDER BY 1")"

if [[ -n "$LEFT" ]]; then
  echo "FAIL: integration tests left objects behind in $DB_NAME:" >&2
  echo "$LEFT" >&2
  exit 1
fi
echo "OK: nothing left behind after two runs"
