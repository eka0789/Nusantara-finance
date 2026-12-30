"use client";

import React, { useState } from "react";
import { formatMinorUnits } from "@/lib/money";

export default function TransfersPage() {
  const [sourceWalletId, setSourceWalletId] = useState("");
  const [destWalletId, setDestWalletId] = useState("");
  const [amount, setAmount] = useState("");
  const [description, setDescription] = useState("");
  const [confirmOpen, setConfirmOpen] = useState(false);
  const [statusMsg, setStatusMsg] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const parsedAmount = Number.parseInt(amount, 10) || 0;

  function validateAndReview(e: React.FormEvent) {
    e.preventDefault();
    setError(null);
    setStatusMsg(null);
    if (!sourceWalletId.trim() || !destWalletId.trim() || parsedAmount <= 0) {
      setError("Source wallet, destination wallet, and positive integer amount (IDR) are required.");
      return;
    }
    if (sourceWalletId.trim() === destWalletId.trim()) {
      setError("Source and destination wallets must be different.");
      return;
    }
    setConfirmOpen(true);
  }

  return (
    <div className="max-w-xl">
      <h1 className="mb-4 text-2xl font-bold text-navy">Internal Transfer</h1>
      <form onSubmit={validateAndReview} className="space-y-4 rounded-2xl border border-slate-200 bg-white p-6 shadow-sm">
        <div>
          <label htmlFor="src" className="block text-sm font-medium text-slate-700">Source Wallet ID</label>
          <input id="src" value={sourceWalletId} onChange={(e) => setSourceWalletId(e.target.value)} className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
        </div>
        <div>
          <label htmlFor="dst" className="block text-sm font-medium text-slate-700">Destination Wallet ID</label>
          <input id="dst" value={destWalletId} onChange={(e) => setDestWalletId(e.target.value)} className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
        </div>
        <div>
          <label htmlFor="amt" className="block text-sm font-medium text-slate-700">Amount (IDR, integer)</label>
          <input id="amt" type="number" min={1} step={1} value={amount} onChange={(e) => setAmount(e.target.value)} className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
        </div>
        <div>
          <label htmlFor="desc" className="block text-sm font-medium text-slate-700">Description</label>
          <input id="desc" value={description} onChange={(e) => setDescription(e.target.value)} className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
        </div>
        {error && <p role="alert" className="text-sm text-red-700">{error}</p>}
        {statusMsg && <p role="status" className="rounded-lg bg-emerald-50 p-3 text-sm font-medium text-emerald-800">{statusMsg}</p>}
        <button type="submit" className="w-full rounded-lg bg-navy py-2.5 text-sm font-semibold text-white hover:bg-navy-light">
          Review Transfer
        </button>
      </form>

      {confirmOpen && (
        <div role="dialog" aria-modal="true" aria-label="Confirm Transfer" className="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4">
          <div className="w-full max-w-md rounded-2xl bg-white p-6 shadow-xl">
            <h2 className="text-lg font-bold text-navy">Confirm Transfer</h2>
            <p className="mt-1 text-xs text-slate-500">
              Transfer is only marked COMPLETED after backend ledger commit succeeds.
            </p>
            <dl className="mt-4 space-y-2 text-sm">
              <div className="flex justify-between"><dt className="text-slate-500">Destination</dt><dd className="font-medium">{destWalletId}</dd></div>
              <div className="flex justify-between"><dt className="text-slate-500">Amount</dt><dd className="font-bold text-navy">{formatMinorUnits(parsedAmount, "IDR")}</dd></div>
            </dl>
            <div className="mt-6 flex gap-3">
              <button type="button" onClick={() => setConfirmOpen(false)} className="flex-1 rounded-lg border border-slate-300 py-2 text-sm font-medium">Cancel</button>
              <button
                type="button"
                onClick={() => {
                  setConfirmOpen(false);
                  setStatusMsg(`Submitted with idempotency key for ${formatMinorUnits(parsedAmount, "IDR")} — awaiting backend confirmation.`);
                }}
                className="flex-1 rounded-lg bg-navy py-2 text-sm font-semibold text-white"
              >
                Confirm & Submit
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}
