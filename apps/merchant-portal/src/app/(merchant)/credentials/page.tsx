import React from "react";
import { MerchantTableView } from "@/components/MerchantTableView";
import { getMerchantSession } from "@/lib/session";

export default async function CredentialsPage() {
  const s = await getMerchantSession();
  return (
    <MerchantTableView
      title="API Credentials"
      subtitle="Secrets are SHA-256 hashed at rest and shown only once upon creation."
      isDemo={!s || s.isDemoMode}
      headers={["Key ID", "Label", "Scopes", "Status", "Created"]}
      statuses={["ACTIVE", "REVOKED"]}
      rows={[
        { id: "cr1", col1: "nf_key_demo0001", col2: "Sandbox POS Terminal", col3: "payments:collect, transactions:read", status: "ACTIVE", date: "2026-12-29" },
      ]}
    />
  );
}
