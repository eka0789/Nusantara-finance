"use client";

import React, { useState } from "react";

export default function PaymentsPage() {
  const [biller, setBiller] = useState("PLN");
  const [customerNumber, setCustomerNumber] = useState("");
  const [amount, setAmount] = useState("");
  const [msg, setMsg] = useState<string | null>(null);

  return (
    <div className="max-w-xl">
      <h1 className="mb-4 text-2xl font-bold text-navy">Payments & Bills</h1>
      <form
        onSubmit={(e) => {
          e.preventDefault();
          setMsg(`Payment order prepared for ${biller} (${customerNumber}) — Rp ${amount}.`);
        }}
        className="space-y-4 rounded-2xl border border-slate-200 bg-white p-6 shadow-sm"
      >
        <div>
          <label htmlFor="biller" className="block text-sm font-medium text-slate-700">Biller</label>
          <select id="biller" value={biller} onChange={(e) => setBiller(e.target.value)} className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm">
            <option value="PLN">PLN Electricity</option>
            <option value="PDAM">PDAM Water</option>
            <option value="TELKOM">Telkom / IndiHome</option>
          </select>
        </div>
        <div>
          <label htmlFor="custNo" className="block text-sm font-medium text-slate-700">Customer Number</label>
          <input id="custNo" required value={customerNumber} onChange={(e) => setCustomerNumber(e.target.value)} className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
        </div>
        <div>
          <label htmlFor="billAmt" className="block text-sm font-medium text-slate-700">Amount (IDR)</label>
          <input id="billAmt" type="number" min={1000} required value={amount} onChange={(e) => setAmount(e.target.value)} className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
        </div>
        {msg && <p role="status" className="rounded-lg bg-amber-50 p-3 text-sm text-amber-900">{msg}</p>}
        <button type="submit" className="w-full rounded-lg bg-navy py-2.5 text-sm font-semibold text-white">Submit Payment Order</button>
      </form>
    </div>
  );
}
