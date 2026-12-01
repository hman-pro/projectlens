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
  if ! psql -X "$ADMIN_URL" -qc "DROP DATABASE IF EXISTS \"$DB_NAME\" WITH (FORCE)" >/dev/null; then
    echo "warning: could not drop throwaway database $DB_NAME; drop it by hand" >&2
  fi
}
trap cleanup EXIT

psql -X "$ADMIN_URL" -v ON_ERROR_STOP=1 -qc "CREATE DATABASE \"$DB_NAME\""

# Run go test directly, not `make test-int`: the Makefile's `-include .env` beats the
# environment, so under make a repo-root .env would redirect the suite to the dev database.
export PROJECTLENS_DATABASE_URL="$FRESH_URL"
for run in 1 2; do
  echo "== integration run $run/2 on $DB_NAME =="
  go test -tags integration -count=1 ./...
done

# testdb.Root always creates the vector extension, so its absence means the suite never
# reached the fresh database.
if [[ "$(psql -X "$FRESH_URL" -v ON_ERROR_STOP=1 -Atc "SELECT 1 FROM pg_extension WHERE extname='vector'")" != "1" ]]; then
  echo "FAIL: suite did not run against $DB_NAME (vector extension missing)" >&2
  exit 1
fi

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
