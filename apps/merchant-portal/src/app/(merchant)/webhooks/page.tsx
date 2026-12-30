import React from "react";
import { MerchantTableView } from "@/components/MerchantTableView";
import { getMerchantSession } from "@/lib/session";

export default async function WebhooksPage() {
  const s = await getMerchantSession();
  return (
    <MerchantTableView
      title="Webhooks & Callbacks"
      subtitle="HMAC-SHA256 signed callbacks with ±5m timestamp validation, replay protection, and DLQ tracking."
      isDemo={!s || s.isDemoMode}
      headers={["Event ID", "Provider Ref", "Event Type", "Status", "Received"]}
      statuses={["PROCESSED", "DUPLICATE", "DEAD_LETTERED"]}
      rows={[
        { id: "wb1", col1: "evt-demo-101", col2: "SBX-QR-001", col3: "PAYMENT_SUCCEEDED", status: "PROCESSED", date: "2026-12-30" },
      ]}
    />
  );
}
