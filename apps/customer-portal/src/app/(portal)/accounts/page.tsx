import React from "react";
import { DemoBanner } from "@/components/DemoBanner";
import { apiFetch } from "@/lib/api";
import { getServerSession } from "@/lib/session";

interface AccountRow {
  id: string;
  accountNumber: string;
  accountType: string;
  currency: string;
  status: string;
}

const DEMO_ROWS: AccountRow[] = [
  { id: "demo-1", accountNumber: "NF-DEMO-0001", accountType: "PERSONAL", currency: "IDR", status: "ACTIVE" },
  { id: "demo-2", accountNumber: "NF-DEMO-0002", accountType: "PERSONAL", currency: "USD", status: "ACTIVE" },
];

export default async function AccountsPage() {
  const session = await getServerSession();
  const { data, isDemoFixture } = await apiFetch<AccountRow[]>("/api/v1/accounts", {
    token: session?.accessToken,
    demoFallback: DEMO_ROWS,
  });

  return (
    <div>
      <h1 className="mb-4 text-2xl font-bold text-navy">Accounts</h1>
      <DemoBanner visible={isDemoFixture} />
      <div className="grid gap-4 md:grid-cols-2">
        {data.map((acc) => (
          <div key={acc.id} className="rounded-2xl border border-slate-200 bg-white p-5 shadow-sm">
            <div className="flex items-center justify-between">
              <span className="font-bold text-navy">{acc.accountNumber}</span>
              <span className="rounded-full bg-emerald-50 px-2.5 py-0.5 text-xs font-semibold text-emerald-700">
                {acc.status}
              </span>
            </div>
            <p className="mt-2 text-sm text-slate-600">
              Type: {acc.accountType} • Currency: {acc.currency}
            </p>
          </div>
        ))}
      </div>
    </div>
  );
}
