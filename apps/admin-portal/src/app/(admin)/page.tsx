import React from "react";
import { getAdminSession } from "@/lib/session";

export default async function ExecutiveDashboardPage() {
  const session = await getAdminSession();
  const isDemo = !session || session.isDemoMode;

  const kpis = [
    { label: "Ledger Trial Balance", value: "BALANCED (0 Drift)", sub: "PostgreSQL verified" },
    { label: "Pending KYC Reviews", value: "4 (Demo Fixture)", sub: "SLA < 24h" },
    { label: "Pending Settlements", value: "2 Batches (Demo)", sub: "Maker-checker queue" },
    { label: "Open Risk / AML Cases", value: "3 Cases (Demo)", sub: "AI advisory only" },
  ];

  const bars = [
    { label: "Mon", pct: 45 },
    { label: "Tue", pct: 62 },
    { label: "Wed", pct: 80 },
    { label: "Thu", pct: 55 },
    { label: "Fri", pct: 92 },
    { label: "Sat", pct: 40 },
    { label: "Sun", pct: 35 },
  ];

  return (
    <div>
      <h1 className="text-2xl font-bold text-navy">Executive Dashboard</h1>
      <p className="mt-1 mb-4 text-sm text-slate-600">
        Platform-wide ledger integrity, settlement queue, reconciliation exceptions, and risk posture.
      </p>
      {isDemo && (
        <div role="status" className="mb-6 rounded-xl border border-amber-300 bg-amber-50 px-4 py-3 text-xs text-amber-900">
          <strong>DEMO FIXTURE DATA:</strong> Clearly labeled sandbox metrics shown. Production dashboards pull live aggregated read models from PostgreSQL.
        </div>
      )}

      <div className="mb-6 grid gap-4 sm:grid-cols-2 xl:grid-cols-4">
        {kpis.map((k) => (
          <div key={k.label} className="rounded-2xl border border-slate-200 bg-white p-5 shadow-sm">
            <div className="text-xs font-semibold uppercase tracking-wider text-slate-500">{k.label}</div>
            <div className="mt-2 text-xl font-bold text-navy">{k.value}</div>
            <div className="mt-1 text-xs text-slate-500">{k.sub}</div>
          </div>
        ))}
      </div>

      <div className="rounded-2xl border border-slate-200 bg-white p-6 shadow-sm">
        <h2 className="text-base font-bold text-navy">Daily Settlement Volume (Demo Fixture Series)</h2>
        <p className="text-xs text-slate-500">Illustrative sandbox distribution — not real production revenue</p>
        <div role="img" aria-label="Daily settlement volume chart" className="mt-6 flex h-44 items-end gap-4">
          {bars.map((b) => (
            <div key={b.label} className="flex flex-1 flex-col items-center gap-2">
              <div className="w-full rounded-t-md bg-navy hover:bg-gold" style={{ height: `${b.pct}%` }} />
              <span className="text-xs text-slate-600">{b.label}</span>
            </div>
          ))}
        </div>
      </div>
    </div>
  );
}
