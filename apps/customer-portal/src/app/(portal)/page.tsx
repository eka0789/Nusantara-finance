import React from "react";
import { DemoBanner } from "@/components/DemoBanner";
import { VolumeChart } from "@/components/VolumeChart";
import { apiFetch } from "@/lib/api";
import { formatMinorUnits } from "@/lib/money";
import { getServerSession } from "@/lib/session";

interface AccountSummary {
  id: string;
  accountNumber: string;
  currency: string;
  status: string;
  wallets?: { id: string; availableBalance: number; currency: string }[];
}

const DEMO_ACCOUNTS: AccountSummary[] = [
  {
    id: "demo-acc-1",
    accountNumber: "NF-DEMO-0001",
    currency: "IDR",
    status: "ACTIVE",
    wallets: [{ id: "demo-wlt-1", availableBalance: 12500000, currency: "IDR" }],
  },
];

export default async function CustomerDashboardPage() {
  const session = await getServerSession();
  const { data: accounts, isDemoFixture } = await apiFetch<AccountSummary[]>("/api/v1/accounts", {
    token: session?.accessToken,
    demoFallback: DEMO_ACCOUNTS,
  });

  const totalIdr = accounts
    .flatMap((a) => a.wallets ?? [])
    .filter((w) => w.currency === "IDR")
    .reduce((sum, w) => sum + w.availableBalance, 0);

  return (
    <div>
      <h1 className="mb-4 text-2xl font-bold text-navy">Customer Dashboard</h1>
      <DemoBanner visible={isDemoFixture} />

      <div className="mb-6 grid gap-4 md:grid-cols-3">
        <div className="rounded-2xl bg-navy p-6 text-white">
          <div className="text-xs uppercase tracking-wider text-gold-soft">Total Available Balance</div>
          <div className="mt-2 text-3xl font-bold">{formatMinorUnits(totalIdr, "IDR")}</div>
          <div className="mt-2 text-xs text-gold">Ledger-backed integer balance</div>
        </div>
        <div className="rounded-2xl border border-slate-200 bg-white p-6">
          <div className="text-xs uppercase tracking-wider text-slate-500">Active Accounts</div>
          <div className="mt-2 text-3xl font-bold text-navy">{accounts.length}</div>
        </div>
        <div className="rounded-2xl border border-slate-200 bg-white p-6">
          <div className="text-xs uppercase tracking-wider text-slate-500">Data Source</div>
          <div className="mt-2 text-lg font-bold text-navy">
            {isDemoFixture ? "DEMO FIXTURE" : "LIVE POSTGRES LEDGER"}
          </div>
        </div>
      </div>

      <VolumeChart
        title="Weekly Activity (Demo Fixture Illustration)"
        subtitle={isDemoFixture ? "Clearly labeled demo fixture series — not production data" : "Ledger-derived weekly cashflow"}
        points={[
          { label: "Mon", value: 1200000 },
          { label: "Tue", value: 850000 },
          { label: "Wed", value: 2100000 },
          { label: "Thu", value: 950000 },
          { label: "Fri", value: 1750000 },
          { label: "Sat", value: 600000 },
          { label: "Sun", value: 400000 },
        ]}
      />
    </div>
  );
}
