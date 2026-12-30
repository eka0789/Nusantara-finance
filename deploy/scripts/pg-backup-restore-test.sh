#!/usr/bin/env sh
# PostgreSQL Backup & Restoration Verification Drill
# Dumps a test database, restores into a fresh verification DB, and asserts
# schema state and all double-entry financial invariants (failing closed on any breach).
set -eu
umask 077

PG_USER="${POSTGRES_USER:-nusantara}"
SRC_DB="${SRC_DB:-nusantara_finance_test}"
DST_DB="${DST_DB:-nusantara_finance_restore_verify_test}"
DUMP_FILE="/tmp/nf_backup_$(date +%Y%m%d%H%M%S).dump"

cleanup() {
  rm -f "${DUMP_FILE}"
  psql -U "${PG_USER}" -d postgres -v ON_ERROR_STOP=1 -c "DROP DATABASE IF EXISTS \"${DST_DB}\";" >/dev/null 2>&1 || true
}
trap cleanup EXIT

START_TS=$(date +%s)
echo "[1/5] Creating custom-format backup from ${SRC_DB}..."
pg_dump -U "${PG_USER}" -Fc -d "${SRC_DB}" -f "${DUMP_FILE}"

echo "[2/5] Recreating isolated verification database ${DST_DB}..."
psql -U "${PG_USER}" -d postgres -v ON_ERROR_STOP=1 -c "DROP DATABASE IF EXISTS \"${DST_DB}\";"
psql -U "${PG_USER}" -d postgres -v ON_ERROR_STOP=1 -c "CREATE DATABASE \"${DST_DB}\";"

echo "[3/5] Restoring backup into ${DST_DB}..."
pg_restore -U "${PG_USER}" -d "${DST_DB}" --no-owner --exit-on-error "${DUMP_FILE}"

echo "[4/5] Asserting schema migrations and double-entry financial invariants..."
DIRTY=$(psql -U "${PG_USER}" -d "${DST_DB}" -tAc "SELECT dirty FROM public.schema_migrations LIMIT 1;")
if [ "${DIRTY}" != "f" ]; then
  echo "FAIL: schema_migrations.dirty=${DIRTY} (expected f)" >&2
  exit 1
fi

UNBAL_CURR=$(psql -U "${PG_USER}" -d "${DST_DB}" -tAc "
  SELECT COUNT(*) FROM (
    SELECT currency FROM ledger.journal_entries GROUP BY currency
    HAVING SUM(CASE WHEN side='DEBIT' THEN amount ELSE 0 END) <> SUM(CASE WHEN side='CREDIT' THEN amount ELSE 0 END)
  ) x;")
if [ "${UNBAL_CURR}" != "0" ]; then
  echo "FAIL: unbalanced_currencies=${UNBAL_CURR} (expected 0)" >&2
  exit 1
fi

UNBAL_JRN=$(psql -U "${PG_USER}" -d "${DST_DB}" -tAc "
  SELECT COUNT(*) FROM (
    SELECT journal_id FROM ledger.journal_entries GROUP BY journal_id
    HAVING SUM(CASE WHEN side='DEBIT' THEN amount ELSE 0 END) <> SUM(CASE WHEN side='CREDIT' THEN amount ELSE 0 END)
  ) x;")
if [ "${UNBAL_JRN}" != "0" ]; then
  echo "FAIL: unbalanced_journals=${UNBAL_JRN} (expected 0)" >&2
  exit 1
fi

NEG_BAL=$(psql -U "${PG_USER}" -d "${DST_DB}" -tAc "
  SELECT COUNT(*) FROM ledger.balance_projections
  WHERE allow_negative = false AND (posted_balance < 0 OR available_balance < 0);")
if [ "${NEG_BAL}" != "0" ]; then
  echo "FAIL: negative_non_negative_accounts=${NEG_BAL} (expected 0)" >&2
  exit 1
fi

PROJ_DRIFT=$(psql -U "${PG_USER}" -d "${DST_DB}" -tAc "
  SELECT COUNT(*) FROM ledger.balance_projections bp
  LEFT JOIN (
    SELECT ledger_account_id,
           COALESCE(SUM(CASE WHEN side = 'DEBIT' THEN amount ELSE -amount END), 0) AS net_debit
    FROM ledger.journal_entries GROUP BY ledger_account_id
  ) je ON je.ledger_account_id = bp.ledger_account_id
  WHERE bp.posted_balance <> CASE WHEN bp.normal_balance = 'DEBIT' THEN COALESCE(je.net_debit, 0) ELSE -COALESCE(je.net_debit, 0) END;")
if [ "${PROJ_DRIFT}" != "0" ]; then
  echo "FAIL: balance_projection_drift=${PROJ_DRIFT} (expected 0)" >&2
  exit 1
fi

echo "[5/5] All 5 invariants verified (dirty=f, unbalanced_currencies=0, unbalanced_journals=0, negative_accounts=0, projection_drift=0)."
END_TS=$(date +%s)
echo "Backup & Restore Drill PASSED in $((END_TS - START_TS))s."
