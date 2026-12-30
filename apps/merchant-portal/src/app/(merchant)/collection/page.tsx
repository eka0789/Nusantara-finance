"use client";

import React, { useState } from "react";

export default function CollectionPage() {
  const [providerRef, setProviderRef] = useState("");
  const [gross, setGross] = useState("");
  const [msg, setMsg] = useState<string | null>(null);

  const grossInt = Number.parseInt(gross, 10) || 0;
  const fee = Math.ceil((grossInt * 100) / 10000); // 100 bps (1%) MDR preview
  const net = Math.max(0, grossInt - fee);

  return (
    <div className="max-w-xl">
      <h1 className="mb-4 text-2xl font-bold text-navy">Payment Collection</h1>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          setMsg(`Collection prepared (${providerRef}): Gross Rp ${grossInt}, MDR Fee Rp ${fee}, Net Rp ${net}.`);
        }}
        className="space-y-4 rounded-2xl border border-slate-200 bg-white p-6 shadow-sm"
      >
        <div>
          <label htmlFor="pref" className="block text-sm font-medium text-slate-700">Provider Reference</label>
          <input id="pref" required value={providerRef} onChange={(e) => setProviderRef(e.target.value)} className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
        </div>
        <div>
          <label htmlFor="gross" className="block text-sm font-medium text-slate-700">Gross Amount (IDR, integer)</label>
          <input id="gross" type="number" min={1000} required value={gross} onChange={(e) => setGross(e.target.value)} className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
        </div>
        <div className="rounded-lg bg-slate-50 p-3 text-xs text-slate-700">
          Estimated MDR (100 bps): <strong>Rp {fee}</strong> • Net to Collection Wallet: <strong>Rp {net}</strong>
        </div>
        {msg && <p role="status" className="rounded-lg bg-emerald-50 p-3 text-sm text-emerald-900">{msg}</p>}
        <button type="submit" className="w-full rounded-lg bg-navy py-2.5 text-sm font-semibold text-white">Collect Payment</button>
      </form>
    </div>
  );
}
