"use client";

import React, { useState } from "react";

export default function DisbursementPage() {
  const [bankCode, setBankCode] = useState("SBXBANK");
  const [accountNumber, setAccountNumber] = useState("");
  const [amount, setAmount] = useState("");
  const [msg, setMsg] = useState<string | null>(null);

  return (
    <div className="max-w-xl">
      <h1 className="mb-4 text-2xl font-bold text-navy">Outbound Disbursement</h1>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          setMsg(`Disbursement request prepared for ${bankCode} ${accountNumber} — Rp ${amount}. Timeouts remain UNKNOWN until reconciled.`);
        }}
        className="space-y-4 rounded-2xl border border-slate-200 bg-white p-6 shadow-sm"
      >
        <div>
          <label htmlFor="dbank" className="block text-sm font-medium text-slate-700">Bank Code</label>
          <input id="dbank" required value={bankCode} onChange={(e) => setBankCode(e.target.value)} className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
        </div>
        <div>
          <label htmlFor="dacc" className="block text-sm font-medium text-slate-700">Destination Account Number</label>
          <input id="dacc" required value={accountNumber} onChange={(e) => setAccountNumber(e.target.value)} className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
        </div>
        <div>
          <label htmlFor="damt" className="block text-sm font-medium text-slate-700">Amount (IDR)</label>
          <input id="damt" type="number" min={10000} required value={amount} onChange={(e) => setAmount(e.target.value)} className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
        </div>
        {msg && <p role="status" className="rounded-lg bg-amber-50 p-3 text-sm text-amber-900">{msg}</p>}
        <button type="submit" className="w-full rounded-lg bg-navy py-2.5 text-sm font-semibold text-white">Submit Disbursement</button>
      </form>
    </div>
  );
}
