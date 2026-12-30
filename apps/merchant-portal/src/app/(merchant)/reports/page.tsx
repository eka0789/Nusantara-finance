import React from "react";
import { MerchantTableView } from "@/components/MerchantTableView";
import { getMerchantSession } from "@/lib/session";

export default async function ReportsPage() {
  const s = await getMerchantSession();
  return (
    <MerchantTableView
      title="Settlement & Reconciliation Reports"
      subtitle="Statement reconciliation reports showing matched, delayed, duplicated, missing, and mismatched items."
      isDemo={!s || s.isDemoMode}
      headers={["Report Ref", "Provider", "Summary", "Status", "Generated"]}
      statuses={["COMPLETED", "COMPLETED_WITH_EXCEPTIONS"]}
      rows={[
        { id: "rp1", col1: "STMT-DEMO-20261230", col2: "SANDBOX_MOCK", col3: "41 matched, 1 delayed", status: "COMPLETED_WITH_EXCEPTIONS", date: "2026-12-30" },
      ]}
    />
  );
}
