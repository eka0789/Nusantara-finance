const PRECISIONS: Record<string, number> = {
  IDR: 0,
  JPY: 0,
  USD: 2,
  SGD: 2,
  EUR: 2,
  MYR: 2,
  BHD: 3,
};

/** Exact integer minor-unit formatting. Never converts through floating point. */
export function formatMinorUnits(minorUnits: number, currency: string): string {
  const code = currency.trim().toUpperCase();
  const precision = PRECISIONS[code] ?? 2;
  const neg = minorUnits < 0;
  const abs = Math.abs(Math.trunc(minorUnits));
  const scale = 10 ** precision;
  const major = Math.floor(abs / scale);
  const minor = abs % scale;

  const sep = code === "IDR" ? "." : ",";
  const dec = code === "IDR" ? "," : ".";
  const majorStr = String(major).replace(/\B(?=(\d{3})+(?!\d))/g, sep);
  const prefix = code === "IDR" ? "Rp " : `${code} `;
  const sign = neg ? "-" : "";

  if (precision === 0) return `${sign}${prefix}${majorStr}`;
  return `${sign}${prefix}${majorStr}${dec}${String(minor).padStart(precision, "0")}`;
}
