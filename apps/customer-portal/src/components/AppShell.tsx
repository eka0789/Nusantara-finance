"use client";

import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
import React from "react";

export interface NavItem {
  href: string;
  label: string;
  permission?: string;
}

const CUSTOMER_NAV: NavItem[] = [
  { href: "/", label: "Dashboard", permission: "account.read" },
  { href: "/accounts", label: "Accounts", permission: "account.read" },
  { href: "/wallet", label: "Wallet", permission: "wallet.read" },
  { href: "/transfers", label: "Transfers", permission: "transfer.create" },
  { href: "/payments", label: "Payments", permission: "payment.create" },
  { href: "/statements", label: "Statements", permission: "transaction.read" },
  { href: "/profile", label: "Profile", permission: "profile.read.self" },
  { href: "/security", label: "Security", permission: "profile.read.self" },
];

export function AppShell({
  email,
  permissions,
  children,
}: {
  email: string;
  permissions: string[];
  children: React.ReactNode;
}) {
  const pathname = usePathname();
  const router = useRouter();

  const visibleNav = CUSTOMER_NAV.filter(
    (item) => !item.permission || permissions.includes(item.permission)
  );

  async function handleLogout() {
    await fetch("/api/auth/logout", { method: "POST" });
    router.push("/login");
    router.refresh();
  }

  return (
    <div className="flex min-h-screen flex-col md:flex-row">
      <aside className="w-full bg-navy text-white md:w-64 md:shrink-0">
        <div className="border-b border-navy-light px-6 py-5">
          <div className="text-lg font-bold tracking-wide text-gold">Nusantara Finance</div>
          <div className="text-xs text-slate-300">Customer Portal</div>
        </div>
        <nav aria-label="Customer portal navigation" className="flex flex-wrap gap-1 p-3 md:flex-col">
          {visibleNav.map((item) => {
            const active = pathname === item.href;
            return (
              <Link
                key={item.href}
                href={item.href}
                className={`rounded-lg px-3.5 py-2.5 text-sm font-medium transition ${
                  active ? "bg-gold text-navy font-semibold" : "text-slate-200 hover:bg-navy-light"
                }`}
              >
                {item.label}
              </Link>
            );
          })}
        </nav>
        <div className="mt-auto border-t border-navy-light p-4 text-xs text-slate-300">
          <div className="truncate font-medium text-white">{email}</div>
          <button
            type="button"
            onClick={handleLogout}
            className="mt-2 w-full rounded-lg border border-gold/60 px-3 py-1.5 text-center text-gold hover:bg-gold hover:text-navy"
          >
            Sign Out
          </button>
        </div>
      </aside>
      <main className="flex-1 p-6 md:p-8">{children}</main>
    </div>
  );
}
