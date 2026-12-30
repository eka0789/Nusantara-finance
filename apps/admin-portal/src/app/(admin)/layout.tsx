import { redirect } from "next/navigation";
import React from "react";
import { AdminShell } from "@/components/AdminShell";
import { getAdminSession } from "@/lib/session";

export default async function AdminLayout({ children }: { children: React.ReactNode }) {
  const session = await getAdminSession();
  if (!session) redirect("/login");
  return (
    <AdminShell email={session.email} role={session.role} permissions={session.permissions}>
      {children}
    </AdminShell>
  );
}
