import React from "react";
import { MerchantTableView } from "@/components/MerchantTableView";
import { getMerchantSession } from "@/lib/session";

export default async function MerchantTransactionsPage() {
  const s = await getMerchantSession();
  return (
    <MerchantTableView
      title="Merchant Transactions"
      subtitle="Ledger-backed merchant collections with gross, MDR fee, and net settlement amounts."
      isDemo={!s || s.isDemoMode}
      headers={["Reference", "Provider Ref", "Net Amount", "Status", "Collected"]}
      statuses={["COLLECTED", "SETTLED", "REFUNDED", "DISPUTED"]}
      rows={[
        { id: "mt1", col1: "MTX-DEMO-001", col2: "PR-MATCH-1", col3: "Rp 99.000", status: "SETTLED", date: "2026-12-29" },
        { id: "mt2", col1: "MTX-DEMO-002", col2: "PR-SALE-2", col3: "Rp 247.500", status: "COLLECTED", date: "2026-12-30" },
      ]}
    />
  );
}
