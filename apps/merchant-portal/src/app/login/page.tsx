"use client";

import { useRouter } from "next/navigation";
import React, { useState } from "react";

export default function MerchantLoginPage() {
  const router = useRouter();
  const [email, setEmail] = useState("merchant@nusantara.test");
  const [password, setPassword] = useState("");
  const [error, setError] = useState<string | null>(null);

  async function submit(demo: boolean) {
    setError(null);
    const resp = await fetch("/api/auth/login", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ email, password, demo }),
    });
    const data = (await resp.json()) as { error?: string };
    if (!resp.ok) {
      setError(data.error ?? "Login failed.");
      return;
    }
    router.push("/");
    router.refresh();
  }

  return (
    <div className="flex min-h-screen items-center justify-center bg-navy p-4">
      <div className="w-full max-w-md rounded-2xl bg-white p-8 shadow-xl">
        <div className="text-xs font-semibold uppercase tracking-wider text-gold">Nusantara Finance</div>
        <h1 className="mt-1 text-2xl font-bold text-navy">Merchant Portal Sign In</h1>
        <form
          className="mt-6 space-y-4"
          onSubmit={(e) => {
            e.preventDefault();
            void submit(false);
          }}
        >
          <div>
            <label htmlFor="m-email" className="block text-sm font-medium text-slate-700">Email</label>
            <input id="m-email" type="email" required value={email} onChange={(e) => setEmail(e.target.value)} className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
          </div>
          <div>
            <label htmlFor="m-pass" className="block text-sm font-medium text-slate-700">Password</label>
            <input id="m-pass" type="password" value={password} onChange={(e) => setPassword(e.target.value)} className="mt-1 w-full rounded-lg border border-slate-300 px-3 py-2 text-sm" />
          </div>
          {error && <p role="alert" className="text-sm text-red-700">{error}</p>}
          <button type="submit" className="w-full rounded-lg bg-navy py-2.5 text-sm font-semibold text-white">Sign In</button>
          <button type="button" onClick={() => void submit(true)} className="w-full rounded-lg border border-gold py-2.5 text-sm font-semibold text-navy hover:bg-gold-soft">
            Sign In with Demo Fixture
          </button>
        </form>
      </div>
    </div>
  );
}
