# Disaster Recovery, Backup & PITR Runbook

## 1. Recovery Objectives (Target Production Contract)

| Metric | Target | Enforcement Mechanism |
|---|---|---|
| **RPO (Recovery Point Objective)** | `<= 5 seconds` (zero committed financial loss) | PostgreSQL 16 synchronous replication (`synchronous_commit = on`, `minSyncReplicas: 1`) + continuous WAL archiving to AES-256 encrypted object storage |
| **RTO (Recovery Time Objective)** | `<= 15 minutes` (regional failover / PITR restore) | CloudNativePG automated failover (< 60s intra-region) + scripted PITR basebackup restore (< 15m cross-region) |
| **Backup Retention** | `35 days` basebackups + continuous WAL; compliance archive `>= 5–10 years` per Indonesian regulation | `ScheduledBackup` daily 02:00 UTC + immutable object-lock bucket |

## 2. Deployment Rollback Procedure

1. Identify failed release: `helm history nusantara -n nusantara-finance-prod`
2. Roll back atomically: `helm rollback nusantara <revision> -n nusantara-finance-prod --wait`
3. Verify `/health/ready` returns `200 OK` and Prometheus 5xx rate drops below `0.5%`.
4. **Never** run destructive `migrate down` on production financial tables; all schema migrations follow expand/contract backward compatibility.

## 3. PostgreSQL PITR Restoration Drill Procedure

1. Restore basebackup + WAL up to target timestamp (`recovery_target_time`) into an isolated verification database (`*_restore_verify_test`).
2. Run all 5 SQL financial invariant checks from [financial_core_queries.sql](sql/financial_core_queries.sql):
   - Zero unbalanced journals
   - Global trial balance per currency == 0 variance
   - Zero balance projection drift vs `ledger.journal_entries`
   - Zero negative balances on non-negative accounts
   - Zero missing outbox/audit records
3. Record measured restore duration and row checksums in the quarterly DR audit log.
