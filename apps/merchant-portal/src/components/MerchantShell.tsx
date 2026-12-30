"use client";

import Link from "next/link";
import { usePathname, useRouter } from "next/navigation";
import React from "react";

const MERCHANT_NAV = [
  { href: "/", label: "Dashboard", perm: "merchant.read" },
  { href: "/collection", label: "Payment Collection", perm: "merchant.collect" },
  { href: "/qr", label: "QR Management", perm: "payment.create" },
  { href: "/transactions", label: "Transactions", perm: "merchant.read" },
  { href: "/settlements", label: "Settlements", perm: "merchant.read" },
  { href: "/disbursement", label: "Disbursement", perm: "payment.create" },
  { href: "/credentials", label: "API Credentials", perm: "merchant.manage" },
  { href: "/webhooks", label: "Webhooks", perm: "merchant.manage" },
  { href: "/reports", label: "Reports", perm: "merchant.read" },
];

export function MerchantShell({
  email,
  merchantCode,
  permissions,
  children,
}: {
  email: string;
  merchantCode: string;
  permissions: string[];
  children: React.ReactNode;
}) {
  const pathname = usePathname();
  const router = useRouter();
  const visible = MERCHANT_NAV.filter((n) => permissions.includes(n.perm));

  async function logout() {
    await fetch("/api/auth/logout", { method: "POST" });
    router.push("/login");
    router.refresh();
  }

  return (
    <div className="flex min-h-screen flex-col md:flex-row">
      <aside className="w-full bg-navy text-white md:w-64 md:shrink-0">
        <div className="border-b border-navy-light px-5 py-4">
          <div className="text-base font-bold text-gold">Nusantara Finance</div>
          <div className="text-xs text-slate-300">Merchant Portal • {merchantCode}</div>
        </div>
        <nav aria-label="Merchant portal navigation" className="flex flex-wrap gap-1 p-3 md:flex-col">
          {visible.map((item) => {
            const active = pathname === item.href;
            return (
              <Link
                key={item.href}
                href={item.href}
                className={`rounded-lg px-3 py-2 text-sm font-medium transition ${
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
      <main className="flex-1 p-6 md:p-8">{children}</main>
    </div>
  );
}
