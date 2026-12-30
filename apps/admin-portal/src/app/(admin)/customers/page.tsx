import React from "react";
import { AdminModuleView } from "@/components/AdminModuleView";
import { ADMIN_MODULES } from "@/lib/adminModules";
import { getAdminSession } from "@/lib/session";

export default async function CustomersPage() {
  const s = await getAdminSession();
  const m = ADMIN_MODULES.customers;
  return <AdminModuleView {...m} rows={m.demoRows} isDemo={!s || s.isDemoMode} />;
}
