"use client";

import React, { useState } from "react";

export default function QrManagementPage() {
  const [label, setLabel] = useState("Kopi Nusantara POS");
  const [qrType, setQrType] = useState("DYNAMIC");
  const [amount, setAmount] = useState("50000");
  const [generated, setGenerated] = useState<string | null>(null);

  return (
    <div className="max-w-xl">
      <h1 className="mb-4 text-2xl font-bold text-navy">QR Management</h1>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          setGenerated(`SANDBOX.QR.${qrType}.IDR.${amount}.${label.replace(/\s+/g, "_")}`);
        }}
        className="space-y-4 rounded-2xl border border-slate-200 bg-white p-6 shadow-sm"
      >
        <div>
          <label htmlFor="qlabel" className="block text-sm font-medium text-slate-700">Merchant Label</label>
          <input id="qlabel" required value={label} onChange={(e) => setLabel(e.target.value)} className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
        </div>
        <div>
          <label htmlFor="qtype" className="block text-sm font-medium text-slate-700">QR Type</label>
          <select id="qtype" value={qrType} onChange={(e) => setQrType(e.target.value)} className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm">
            <option value="DYNAMIC">DYNAMIC</option>
            <option value="STATIC">STATIC</option>
          </select>
        </div>
        <div>
          <label htmlFor="qamt" className="block text-sm font-medium text-slate-700">Amount (IDR)</label>
          <input id="qamt" type="number" min={1000} required value={amount} onChange={(e) => setAmount(e.target.value)} className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
        </div>
        <button type="submit" className="w-full rounded-lg bg-navy py-2.5 text-sm font-semibold text-white">Generate Sandbox QR</button>
        {generated && (
          <div className="rounded-lg border border-gold bg-gold-soft/40 p-4 font-mono text-xs text-navy">
            {generated}
          </div>
        )}
      </form>
    </div>
  );
}
