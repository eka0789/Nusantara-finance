import Link from "next/link";
import React from "react";

export default function UnauthorizedPage() {
  return (
    <div className="flex min-h-screen items-center justify-center bg-slate-50 p-6">
      <div className="max-w-md rounded-2xl border border-red-200 bg-white p-8 text-center shadow-sm">
        <h1 className="text-xl font-bold text-red-700">403 — Access Denied</h1>
        <p className="mt-2 text-sm text-slate-600">
          Your role does not hold the server-side permission required for this administrative module.
        </p>
        <Link href="/" className="mt-6 inline-block rounded-lg bg-navy px-5 py-2 text-sm font-semibold text-white">
          Return to Dashboard
        </Link>
      </div>
    </div>
  );
}
