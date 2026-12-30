"use client";

import React, { useMemo, useState } from "react";

export interface AdminRow {
  id: string;
  col1: string;
  col2: string;
  col3: string;
  status: string;
  updatedAt: string;
}

export function AdminModuleView({
  title,
  description,
  isDemo,
  headers,
  rows,
  statuses,
  actionLabel,
}: {
  title: string;
  description: string;
  isDemo: boolean;
  headers: [string, string, string, string, string];
  rows: AdminRow[];
  statuses: string[];
  actionLabel?: string;
}) {
  const [search, setSearch] = useState("");
  const [status, setStatus] = useState("ALL");
  const [page, setPage] = useState(1);
  const [feedback, setFeedback] = useState<string | null>(null);
  const pageSize = 5;

  const filtered = useMemo(() => {
    const q = search.trim().toLowerCase();
    return rows.filter((r) => {
      if (status !== "ALL" && r.status !== status) return false;
      if (q && !`${r.col1} ${r.col2} ${r.col3} ${r.status}`.toLowerCase().includes(q)) return false;
      return true;
    });
  }, [rows, search, status]);

  const totalPages = Math.max(1, Math.ceil(filtered.length / pageSize));
  const safePage = Math.min(page, totalPages);
  const paged = filtered.slice((safePage - 1) * pageSize, safePage * pageSize);

  return (
    <div>
      <h1 className="text-2xl font-bold text-navy">{title}</h1>
      <p className="mt-1 mb-4 text-sm text-slate-600">{description}</p>
      {isDemo && (
        <div role="status" className="mb-5 rounded-xl border border-amber-300 bg-amber-50 px-4 py-3 text-xs text-amber-900">
          <strong>DEMO FIXTURE DATA:</strong> Clearly labeled sandbox fixtures shown for local preview. Never treat as real production financial metrics.
        </div>
      )}
      {feedback && (
        <div role="status" className="mb-4 rounded-xl border border-emerald-200 bg-emerald-50 px-4 py-2.5 text-sm text-emerald-900">
          {feedback}
        </div>
      )}
      <div className="rounded-2xl border border-slate-200 bg-white p-4 shadow-sm">
        <div className="mb-4 flex flex-wrap items-center gap-3">
          <input
            type="search"
            aria-label={`Search ${title}`}
            placeholder="Search..."
            value={search}
            onChange={(e) => {
              setSearch(e.target.value);
              setPage(1);
            }}
            className="w-full max-w-xs rounded-lg border border-slate-300 px-3 py-2 text-sm"
          />
          <select
            aria-label="Filter status"
            value={status}
            onChange={(e) => {
              setStatus(e.target.value);
              setPage(1);
            }}
            className="rounded-lg border border-slate-300 px-3 py-2 text-sm"
          >
            <option value="ALL">All Statuses</option>
            {statuses.map((s) => (
              <option key={s} value={s}>{s}</option>
            ))}
          </select>
          <span className="ml-auto text-xs text-slate-500">
            {filtered.length} record(s)
          </span>
        </div>
        <div className="overflow-x-auto">
          <table className="w-full text-left text-sm">
            <thead>
              <tr className="border-b border-slate-200 text-xs uppercase text-slate-500">
                {headers.map((h) => (
                  <th key={h} className="px-3 py-2.5 font-semibold">{h}</th>
                ))}
                {actionLabel && <th className="px-3 py-2.5 font-semibold">Action</th>}
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100">
              {paged.map((r) => (
                <tr key={r.id} className="hover:bg-slate-50">
                  <td className="px-3 py-3 font-mono text-xs font-medium text-navy">{r.col1}</td>
                  <td className="px-3 py-3">{r.col2}</td>
                  <td className="px-3 py-3 font-medium">{r.col3}</td>
                  <td className="px-3 py-3">
                    <span className="rounded-full bg-slate-100 px-2.5 py-0.5 text-xs font-semibold text-navy">{r.status}</span>
                  </td>
                  <td className="px-3 py-3 text-xs text-slate-500">{r.updatedAt}</td>
                  {actionLabel && (
                    <td className="px-3 py-3">
                      <button
                        type="button"
                        onClick={() => setFeedback(`${actionLabel} queued for ${r.col1} (maker-checker enforced on backend).`)}
                        className="rounded-lg bg-navy px-3 py-1 text-xs font-semibold text-white hover:bg-navy-light"
                      >
                        {actionLabel}
                      </button>
                    </td>
                  )}
                </tr>
              ))}
            </tbody>
          </table>
        </div>
        <div className="mt-4 flex items-center justify-between text-xs text-slate-600">
          <span>Page {safePage} of {totalPages}</span>
          <div className="flex gap-2">
            <button type="button" disabled={safePage <= 1} onClick={() => setPage((p) => Math.max(1, p - 1))} className="rounded-lg border px-3 py-1 disabled:opacity-40">Previous</button>
            <button type="button" disabled={safePage >= totalPages} onClick={() => setPage((p) => Math.min(totalPages, p + 1))} className="rounded-lg border px-3 py-1 disabled:opacity-40">Next</button>
          </div>
        </div>
      </div>
    </div>
  );
}
