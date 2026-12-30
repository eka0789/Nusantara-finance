import { redirect } from "next/navigation";
import React from "react";
import { AppShell } from "@/components/AppShell";
import { getServerSession } from "@/lib/session";

export default async function PortalLayout({ children }: { children: React.ReactNode }) {
  const session = await getServerSession();
  if (!session) redirect("/login");
  return (
    <AppShell email={session.email} permissions={session.permissions}>
      {children}
    </AppShell>
  );
}
