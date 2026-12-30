import React from "react";

export interface ChartPoint {
  label: string;
  value: number;
}

export function VolumeChart({
  title,
  subtitle,
  points,
}: {
  title: string;
  subtitle: string;
  points: ChartPoint[];
}) {
  const maxVal = Math.max(1, ...points.map((p) => p.value));
  return (
    <div className="rounded-2xl border border-slate-200 bg-white p-5 shadow-sm">
      <div className="mb-4">
        <h2 className="text-base font-bold text-navy">{title}</h2>
        <p className="text-xs text-slate-500">{subtitle}</p>
      </div>
      <div
        role="img"
        aria-label={`${title}: ${points.map((p) => `${p.label} ${p.value}`).join(", ")}`}
        className="flex h-44 items-end gap-3 pt-4"
      >
        {points.map((p) => {
          const pct = Math.max(6, Math.round((p.value / maxVal) * 100));
          return (
            <div key={p.label} className="flex flex-1 flex-col items-center gap-2">
              <div className="w-full rounded-t-md bg-navy transition-all hover:bg-gold" style={{ height: `${pct}%` }} />
              <span className="text-[11px] font-medium text-slate-600">{p.label}</span>
            </div>
          );
        })}
      </div>
    </div>
  );
}
