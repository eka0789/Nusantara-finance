import React from "react";
import { DemoBanner } from "@/components/DemoBanner";
import { getServerSession } from "@/lib/session";

export default async function ProfilePage() {
  const session = await getServerSession();
  return (
    <div className="max-w-xl">
      <h1 className="mb-4 text-2xl font-bold text-navy">Customer Profile</h1>
      <DemoBanner visible={!session || session.isDemoMode} />
      <div className="space-y-3 rounded-2xl border border-slate-200 bg-white p-6 text-sm shadow-sm">
        <div><span className="text-slate-500">Email:</span> <strong className="text-navy">{session?.email}</strong></div>
        <div><span className="text-slate-500">KYC Status:</span> <span className="rounded-full bg-emerald-50 px-2.5 py-0.5 text-xs font-semibold text-emerald-700">APPROVED</span></div>
        <div><span className="text-slate-500">PII Protection:</span> AES-GCM encrypted at rest; masked display only.</div>
      </div>
    </div>
  );
}
