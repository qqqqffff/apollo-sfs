#!/usr/bin/env bash
#
# apply-migrations.sh — apply every db/migrations/*.sql to the running app DB.
#
# WHY THIS EXISTS
#   The base schema files (db/*.sql) are only executed by Postgres when the data
#   volume is first created (they are mounted at /docker-entrypoint-initdb.d, and
#   Postgres runs that directory exactly once, on an empty data dir — it also does
#   NOT recurse into db/migrations/). There is no migration runner in the Go API.
#   So on any database whose volume predates a schema change, later columns/tables
#   (e.g. drives.drive_type, the nodes table, drives.node_id) never get created,
#   and endpoints that reference them (e.g. /storage/breakdown, /storage/my-servers)
#   return 500. Run this after pulling schema changes to bring an existing DB up
#   to date. Every migration is idempotent (IF [NOT] EXISTS), so re-running is safe.
#
# USAGE
#   ./db/apply-migrations.sh                 # applies to the running Swarm db-app container
#   PSQL="docker compose exec -T db-app psql" ./db/apply-migrations.sh   # docker-compose dev
#   PSQL="psql postgresql://user:pw@host/db" ./db/apply-migrations.sh   # direct psql
#
set -euo pipefail

# ── In-container (initdb) mode ───────────────────────────────────────────────
# db/ is mounted as the Postgres image's /docker-entrypoint-initdb.d
# (docker-stack.yml) and this file is executable, so a BRAND-NEW database runs
# it during initialisation — inside the container, where there is no docker CLI
# and POSTGRES_APP_* aren't set. The base schema files (00_…–064_…) have just
# run (alphabetical order); apply the migrations here too and exit cleanly
# instead of failing the very first start. Host behaviour below is unchanged.
if [[ -n "${PG_MAJOR:-}" && -d /docker-entrypoint-initdb.d ]] && ! command -v docker >/dev/null 2>&1; then
  shopt -s nullglob
  for f in "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"/migrations/*.sql; do
    echo "apply-migrations (initdb): $(basename "$f")"
    psql -v ON_ERROR_STOP=1 --username "${POSTGRES_USER:-postgres}" --dbname "${POSTGRES_DB:-postgres}" -f "$f"
  done
  exit 0
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
MIGRATIONS_DIR="$SCRIPT_DIR/migrations"
STACK_NAME="${STACK_NAME:-apollo-sfs}"

# Load .env from the repo root if present (for POSTGRES_APP_* and the psql target).
if [[ -f "$SCRIPT_DIR/../.env" ]]; then
  set -a; . "$SCRIPT_DIR/../.env"; set +a
fi

# Build the psql invocation. Override with $PSQL to point at any database
# (e.g. a docker-compose dev stack, or a direct psql connection string).
if [[ -n "${PSQL:-}" ]]; then
  run_psql() { $PSQL -v ON_ERROR_STOP=1 "$@"; }
else
  DB_USER="${POSTGRES_APP_USER:?set POSTGRES_APP_USER or PSQL}"
  DB_NAME="${POSTGRES_APP_DB:?set POSTGRES_APP_DB or PSQL}"
  APPDB="$(docker ps -qf "name=${STACK_NAME}_db-app" | head -n1)"
  if [[ -z "$APPDB" ]]; then
    echo "Could not find a running ${STACK_NAME}_db-app container — is the stack deployed?" >&2
    echo "For a docker-compose dev setup, set PSQL, e.g.:" >&2
    echo "  PSQL=\"docker compose exec -T db-app psql\" ./db/apply-migrations.sh" >&2
    exit 1
  fi
  run_psql() {
    docker exec -i "$APPDB" \
      psql -v ON_ERROR_STOP=1 -U "$DB_USER" -d "$DB_NAME" "$@"
  }
fi

shopt -s nullglob
files=("$MIGRATIONS_DIR"/*.sql)
if [[ ${#files[@]} -eq 0 ]]; then
  echo "No migrations found in $MIGRATIONS_DIR" >&2
  exit 1
fi

echo "Applying ${#files[@]} migration(s) to the app database…"
for f in "${files[@]}"; do
  echo "  → $(basename "$f")"
  run_psql -f - < "$f"
done

# ── API login password ──────────────────────────────────────────────────────
# 067_api_db_roles.sql creates the apollo_api login role (non-superuser) that
# the api and node-metrics-ingest services connect as. Its password lives only
# in .env (POSTGRES_API_PASSWORD), so it is (re)applied here on every run —
# which is also how a changed password is rolled out. It is sent over stdin,
# never on a command line (docker exec arguments are visible in `ps`), inside
# a dollar-quoted literal with a random tag so any character is safe.
if [[ -n "${POSTGRES_API_PASSWORD:-}" ]]; then
  tag="pw_$(od -An -N8 -tx1 /dev/urandom | tr -d ' \n')"
  if [[ "$POSTGRES_API_PASSWORD" == *"\$$tag\$"* ]]; then
    echo "POSTGRES_API_PASSWORD contains an unusable sequence — pick another password." >&2
    exit 1
  fi
  echo "  → setting the apollo_api login password (POSTGRES_API_PASSWORD)"
  printf 'ALTER ROLE apollo_api WITH LOGIN PASSWORD $%s$%s$%s$;\n' "$tag" "$POSTGRES_API_PASSWORD" "$tag" \
    | run_psql -q -f - >/dev/null
else
  echo "  ! POSTGRES_API_PASSWORD is not set — the apollo_api role has no password, so the api" >&2
  echo "    cannot log in as it. Add it to .env (./deploy.sh update generates one) and re-run." >&2
fi
echo "Done. All migrations applied (idempotent — safe to re-run)."
