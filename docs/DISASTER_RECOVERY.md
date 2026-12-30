# Nusantara Finance — Disaster Recovery & Rollback Runbook

## 1. Recovery Objectives
- **RPO (Recovery Point Objective):** `<= 5 seconds` (CloudNativePG synchronous replica + continuous WAL archiving to S3/Object Lock with KMS CMK encryption).
- **RTO (Recovery Time Objective):** `<= 15 minutes` (automated Helm rollback or CloudNativePG Point-In-Time Recovery / regional standby failover).
- **Backup Retention:** Daily base backups + continuous WAL archived for 35 days online; compliance archive retained `>= 5–10 years` in an immutable WORM (Object Lock) bucket replicated cross-region.

## 2. Deployment Rollback Procedure (RTO < 3 minutes)
```bash
# Inspect Helm release history (unified namespace: nusantara-finance-prod)
helm history nusantara -n nusantara-finance-prod

# Roll back atomically to the previous known-good revision
helm rollback nusantara 0 -n nusantara-finance-prod --wait --timeout 5m
```
Alternatively, trigger `.github/workflows/cd.yml` (`environment: prod`, `action: rollback`).

## 3. PostgreSQL Point-In-Time Recovery (PITR)
1. Freeze write traffic via Ingress/WAF maintenance rule or scale `nusantara-api` to `0`.
2. Provision a recovery CloudNativePG `Cluster` referencing `barmanObjectStore` with `bootstrap.recovery.recoveryTarget.targetTime: "<RFC3339-UTC>"`.
3. Verify all 5 financial ledger invariants before restoring traffic:
   - `public.schema_migrations.dirty = false`
   - `unbalanced_currencies = 0`
   - `unbalanced_journals = 0`
   - `negative_non_negative_accounts = 0`
   - `balance_projection_drift = 0`
4. Run `deploy/scripts/pg-backup-restore-test.sh` (fails closed on any invariant breach).

## 4. Cryptographic Key & KYC Object Store Recovery
- **Vault/KMS Key Escrow:** `CUSTOMER_PII_ENCRYPTION_KEY`, `MFA_ENCRYPTION_KEY`, and `JWT_SIGNING_SECRET` are stored in HashiCorp Vault / Cloud KMS with multi-region key replication and Shamir/HSM quorum recovery. Without these keys, restored PostgreSQL PII and MFA secrets cannot be decrypted.
- **KYC Document Object Store:** Private encrypted bucket (`ObjectRoot`) must be replicated cross-region with versioning enabled and verified alongside PostgreSQL PITR timestamps.

## 5. Post-PITR Outbox & External Payment Reconciliation
1. Before restarting the outbox relay worker after a PITR restore, pause outbound Kafka/partner dispatches.
2. Run `POST /api/v1/payments/reconcile` against all active payment providers to reconcile any `PROCESSING` or `UNKNOWN` orders that may have completed externally after the recovery timestamp.
3. Resume outbox relay only after reconciliation confirms zero duplicate outbound disbursement risks.

## 6. Automated Backup & Restoration Verification Drill
Execute `deploy/scripts/pg-backup-restore-test.sh` weekly in staging (and quarterly on multi-GB cloud PITR snapshots), recording actual wall-clock RTO and RPO in the incident/audit log.
