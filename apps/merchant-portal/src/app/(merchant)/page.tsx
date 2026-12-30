import React from "react";
import { getMerchantSession } from "@/lib/session";

export default async function MerchantDashboardPage() {
  const s = await getMerchantSession();
  const isDemo = !s || s.isDemoMode;

  return (
    <div>
      <h1 className="text-2xl font-bold text-navy">Merchant Dashboard</h1>
      <p className="mt-1 mb-4 text-sm text-slate-600">
        Collection wallet (CoA 2300) and settled payout wallet (CoA 2100) balances.
      </p>
      {isDemo && (
        <div role="status" className="mb-6 rounded-xl border border-amber-300 bg-amber-50 px-4 py-3 text-xs text-amber-900">
          <strong>DEMO FIXTURE DATA:</strong> Clearly labeled sandbox merchant dashboard figures — not real production revenue.
        </div>
      )}
      <div className="grid gap-4 md:grid-cols-3">
        <div className="rounded-2xl bg-navy p-6 text-white">
          <div className="text-xs uppercase tracking-wider text-gold-soft">Collection Wallet (Unsettled)</div>
          <div className="mt-2 text-2xl font-bold">Rp 39.600.000</div>
          <div className="mt-1 text-xs text-gold">Demo Fixture • CoA 2300</div>
        </div>
        <div className="rounded-2xl border border-slate-200 bg-white p-6">
          <div className="text-xs uppercase tracking-wider text-slate-500">Settled Payout Wallet</div>
          <div className="mt-2 text-2xl font-bold text-navy">Rp 118.400.000</div>
          <div className="mt-1 text-xs text-slate-500">Demo Fixture • CoA 2100</div>
        </div>
        <div className="rounded-2xl border border-slate-200 bg-white p-6">
          <div className="text-xs uppercase tracking-wider text-slate-500">Verification Status</div>
          <div className="mt-2 text-xl font-bold text-emerald-700">VERIFIED</div>
        </div>
      </div>
    </div>
  );
}
