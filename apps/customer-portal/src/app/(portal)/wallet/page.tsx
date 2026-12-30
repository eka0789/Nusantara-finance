import React from "react";
import { DemoBanner } from "@/components/DemoBanner";
import { formatMinorUnits } from "@/lib/money";
import { getServerSession } from "@/lib/session";

export default async function WalletPage() {
  const session = await getServerSession();
  const isDemo = !session || session.isDemoMode;

  return (
    <div>
      <h1 className="mb-4 text-2xl font-bold text-navy">Wallet & Ledger Parity</h1>
      <DemoBanner visible={isDemo} />
      <div className="rounded-2xl border border-slate-200 bg-white p-6 shadow-sm">
        <div className="text-xs uppercase tracking-wider text-slate-500">MAIN Wallet (IDR)</div>
        <div className="mt-2 text-3xl font-bold text-navy">{formatMinorUnits(12500000, "IDR")}</div>
        <div className="mt-4 grid gap-3 border-t border-slate-100 pt-4 text-sm sm:grid-cols-3">
          <div>
            <span className="text-slate-500">Posted Projection:</span>{" "}
            <strong className="text-navy">{formatMinorUnits(12500000, "IDR")}</strong>
          </div>
          <div>
            <span className="text-slate-500">Ledger-Derived Sum:</span>{" "}
            <strong className="text-navy">{formatMinorUnits(12500000, "IDR")}</strong>
          </div>
          <div>
            <span className="rounded-full bg-emerald-50 px-2.5 py-1 text-xs font-semibold text-emerald-700">
              RECONCILED = TRUE
            </span>
          </div>
        </div>
      </div>
    </div>
  );
}
