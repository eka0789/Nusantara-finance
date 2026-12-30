"use client";

import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
import React from "react";

const ADMIN_NAV = [
  { href: "/", label: "Executive Dashboard", perm: "finance.read" },
  { href: "/customers", label: "Customer Management", perm: "customer.read.support" },
  { href: "/kyc", label: "KYC Review", perm: "kyc.review" },
  { href: "/accounts", label: "Account Monitoring", perm: "account.read" },
  { href: "/transactions", label: "Transaction Monitoring", perm: "transaction.read" },
  { href: "/merchants", label: "Merchant Management", perm: "merchant.read" },
  { href: "/settlement", label: "Settlement", perm: "settlement.manage" },
  { href: "/reconciliation", label: "Reconciliation", perm: "reconciliation.manage" },
  { href: "/risk", label: "Risk Cases", perm: "risk.cases.investigate" },
  { href: "/compliance", label: "Compliance & AML", perm: "compliance.aml.review" },
  { href: "/rbac", label: "RBAC", perm: "identity.roles.assign" },
  { href: "/audit", label: "Audit Logs", perm: "audit.read" },
  { href: "/settings", label: "System Config", perm: "admin.manage" },
];

export function AdminShell({
  email,
  role,
  permissions,
  children,
}: {
  email: string;
  role: string;
  permissions: string[];
  children: React.ReactNode;
}) {
  const pathname = usePathname();
  const router = useRouter();
  const allowed = ADMIN_NAV.filter((item) => permissions.includes(item.perm));

  async function logout() {
    await fetch("/api/auth/logout", { method: "POST" });
    router.push("/login");
    router.refresh();
  }

  return (
    <div className="flex min-h-screen flex-col lg:flex-row">
      <aside className="w-full bg-navy text-white lg:w-64 lg:shrink-0">
        <div className="border-b border-navy-light px-5 py-4">
          <div className="text-base font-bold text-gold">Nusantara Finance</div>
          <div className="text-xs text-slate-300">Enterprise Admin • {role}</div>
        </div>
        <nav aria-label="Enterprise admin navigation" className="flex flex-wrap gap-1 p-3 lg:flex-col">
          {allowed.map((item) => {
            const active = pathname === item.href;
            return (
              <Link
                key={item.href}
                href={item.href}
                className={`rounded-lg px-3 py-2 text-xs font-medium transition ${
                  active ? "bg-gold text-navy font-semibold" : "text-slate-200 hover:bg-navy-light"
                }`}
              >
                {item.label}
              </Link>
            );
          })}
        </nav>
        <div className="border-t border-navy-light p-4 text-xs text-slate-300">
          <div className="truncate font-medium text-white">{email}</div>
          <button
            type="button"
            onClick={logout}
            className="mt-2 w-full rounded-lg border border-gold/60 py-1.5 text-gold hover:bg-gold hover:text-navy"
          >
            Sign Out
          </button>
        </div>
      </aside>
      <main className="flex-1 p-6 lg:p-8">{children}</main>
    </div>
  );
}
