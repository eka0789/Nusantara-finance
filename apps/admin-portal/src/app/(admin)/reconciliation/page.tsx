import React from "react";
import { AdminModuleView } from "@/components/AdminModuleView";
import { ADMIN_MODULES } from "@/lib/adminModules";
import { getAdminSession } from "@/lib/session";

export default async function ReconciliationPage() {
  const s = await getAdminSession();
  const m = ADMIN_MODULES.reconciliation;
  return <AdminModuleView {...m} rows={m.demoRows} isDemo={!s || s.isDemoMode} />;
}
