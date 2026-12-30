"use client";

import { useRouter } from "next/navigation";
import React, { useState } from "react";

export default function AdminLoginPage() {
  const router = useRouter();
  const [email, setEmail] = useState("admin@nusantara.test");
  const [password, setPassword] = useState("");
  const [role, setRole] = useState("SUPER_ADMIN");
  const [error, setError] = useState<string | null>(null);

  async function submit(demo: boolean) {
    setError(null);
    const resp = await fetch("/api/auth/login", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ email, password, role, demo }),
    });
    const data = (await resp.json()) as { error?: string };
    if (!resp.ok) {
      setError(data.error ?? "Sign in failed.");
      return;
    }
    router.push("/");
    router.refresh();
  }

  return (
    <div className="flex min-h-screen items-center justify-center bg-navy p-4">
      <div className="w-full max-w-md rounded-2xl bg-white p-8 shadow-xl">
        <div className="text-xs font-semibold uppercase tracking-wider text-gold">Nusantara Finance</div>
        <h1 className="mt-1 text-2xl font-bold text-navy">Enterprise Admin Sign In</h1>
        <form
          className="mt-6 space-y-4"
          onSubmit={(e) => {
            e.preventDefault();
            void submit(false);
          }}
        >
          <div>
            <label htmlFor="a-email" className="block text-sm font-medium text-slate-700">Email</label>
            <input id="a-email" type="email" required value={email} onChange={(e) => setEmail(e.target.value)} className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
          </div>
          <div>
            <label htmlFor="a-pass" className="block text-sm font-medium text-slate-700">Password</label>
            <input id="a-pass" type="password" value={password} onChange={(e) => setPassword(e.target.value)} className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
          </div>
          <div>
            <label htmlFor="a-role" className="block text-sm font-medium text-slate-700">Demo Role Profile (RBAC preview)</label>
            <select id="a-role" value={role} onChange={(e) => setRole(e.target.value)} className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm">
              <option value="SUPER_ADMIN">SUPER_ADMIN (Full Access)</option>
              <option value="COMPLIANCE_OFFICER">COMPLIANCE_OFFICER (KYC, Risk, AML, Audit)</option>
              <option value="OPERATIONS">OPERATIONS (Accounts, Tx, Merchants, Settlement, Recon)</option>
              <option value="AUDITOR">AUDITOR (Read-Only Audit & Finance)</option>
            </select>
          </div>
          {error && <p role="alert" className="text-sm text-red-700">{error}</p>}
          <button type="submit" className="w-full rounded-lg bg-navy py-2.5 text-sm font-semibold text-white">Sign In</button>
          <button type="button" onClick={() => void submit(true)} className="w-full rounded-lg border border-gold py-2.5 text-sm font-semibold text-navy hover:bg-gold-soft">
            Sign In with Demo Fixture ({role})
          </button>
        </form>
      </div>
    </div>
  );
}
