import React from "react";
import { MerchantTableView } from "@/components/MerchantTableView";
import { getMerchantSession } from "@/lib/session";

export default async function MerchantSettlementsPage() {
  const s = await getMerchantSession();
  return (
    <MerchantTableView
      title="Settlements"
      subtitle="Immutable MSTL-... settlement batches reconciled against posted ledger entries."
      isDemo={!s || s.isDemoMode}
      headers={["Batch Ref", "Items", "Net Payout", "Status", "Date"]}
      statuses={["PENDING_APPROVAL", "APPROVED", "EXECUTED", "REJECTED"]}
      rows={[
        { id: "st1", col1: "MSTL-DEMO-001", col2: "42 txns", col3: "Rp 39.400.000", status: "EXECUTED", date: "2026-12-29" },
        { id: "st2", col1: "MSTL-DEMO-002", col2: "18 txns", col3: "Rp 14.800.000", status: "PENDING_APPROVAL", date: "2026-12-30" },
      ]}
    />
  );
}
