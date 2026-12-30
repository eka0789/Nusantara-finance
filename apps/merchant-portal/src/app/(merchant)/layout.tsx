import { redirect } from "next/navigation";
import React from "react";
import { MerchantShell } from "@/components/MerchantShell";
import { getMerchantSession } from "@/lib/session";

export default async function MerchantLayout({ children }: { children: React.ReactNode }) {
  const s = await getMerchantSession();
  if (!s) redirect("/login");
  return (
    <MerchantShell email={s.email} merchantCode={s.merchantCode} permissions={s.permissions}>
      {children}
    </MerchantShell>
  );
}
