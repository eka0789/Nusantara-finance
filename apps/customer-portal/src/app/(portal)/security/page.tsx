import React from "react";
import { getServerSession } from "@/lib/session";

export default async function SecurityPage() {
  const session = await getServerSession();
  return (
    <div className="max-w-xl">
      <h1 className="mb-4 text-2xl font-bold text-navy">Security & Sessions</h1>
      <div className="space-y-4 rounded-2xl border border-slate-200 bg-white p-6 text-sm shadow-sm">
        <div className="flex items-center justify-between">
          <div>
            <div className="font-semibold text-navy">HttpOnly Session Cookie</div>
            <div className="text-xs text-slate-500">Protected against XSS token theft with SameSite=Lax.</div>
          </div>
          <span className="rounded-full bg-emerald-50 px-2.5 py-0.5 text-xs font-semibold text-emerald-700">ACTIVE</span>
        </div>
        <div className="flex items-center justify-between border-t border-slate-100 pt-4">
          <div>
            <div className="font-semibold text-navy">Multi-Factor Authentication (TOTP)</div>
            <div className="text-xs text-slate-500">Enforced for sensitive account and transfer operations.</div>
          </div>
          <span className="text-xs font-semibold text-navy">{session?.isDemoMode ? "DEMO" : "ENABLED"}</span>
        </div>
      </div>
    </div>
  );
}
