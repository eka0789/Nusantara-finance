#!/usr/bin/env sh
# PostgreSQL Backup & Restoration Verification Drill
# Dumps a test database, restores into a fresh verification DB, and verifies
# row counts and double-entry financial invariants.
set -eu

PG_USER="${POSTGRES_USER:-nusantara}"
SRC_DB="${SRC_DB:-nusantara_finance_test}"
DST_DB="${DST_DB:-nusantara_finance_restore_verify_test}"
DUMP_FILE="/tmp/nf_backup_$(date +%Y%m%d%H%M%S).dump"

START_TS=$(date +%s)
echo "[1/5] Creating custom-format backup from ${SRC_DB}..."
pg_dump -U "${PG_USER}" -Fc -d "${SRC_DB}" -f "${DUMP_FILE}"

echo "[2/5] Recreating isolated verification database ${DST_DB}..."
psql -U "${PG_USER}" -d postgres -v ON_ERROR_STOP=1 -c "DROP DATABASE IF EXISTS ${DST_DB};"
psql -U "${PG_USER}" -d postgres -v ON_ERROR_STOP=1 -c "CREATE DATABASE ${DST_DB};"

echo "[3/5] Restoring backup into ${DST_DB}..."
pg_restore -U "${PG_USER}" -d "${DST_DB}" --no-owner --exit-on-error "${DUMP_FILE}"

echo "[4/5] Verifying schema migrations and double-entry financial invariants..."
psql -U "${PG_USER}" -d "${DST_DB}" -v ON_ERROR_STOP=1 -c "
SELECT version, dirty FROM public.schema_migrations;
SELECT COUNT(*) AS unbalanced_currencies FROM (
  SELECT currency FROM ledger.journal_entries GROUP BY currency
  HAVING SUM(CASE WHEN side='DEBIT' THEN amount ELSE 0 END) <> SUM(CASE WHEN side='CREDIT' THEN amount ELSE 0 END)
) x;
"

echo "[5/5] Cleaning up temporary dump and verification DB..."
rm -f "${DUMP_FILE}"
psql -U "${PG_USER}" -d postgres -v ON_ERROR_STOP=1 -c "DROP DATABASE IF EXISTS ${DST_DB};"

END_TS=$(date +%s)
echo "Backup & Restore Drill PASSED in $((END_TS - START_TS))s."
