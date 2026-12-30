import React from "react";

export function DemoBanner({ visible }: { visible: boolean }) {
  if (!visible) return null;
  return (
    <div
      role="status"
      aria-live="polite"
      className="mb-6 rounded-xl border border-amber-300 bg-amber-50 px-4 py-3 text-sm text-amber-900"
    >
      <strong className="font-semibold">DEMO FIXTURE DATA:</strong> Displaying clearly labeled sandbox
      fixture records because no live production session is attached. Never treat demo fixtures as real
      production financial statistics.
    </div>
  );
}
