import React from "react";
import { DataTable } from "@/components/DataTable";
import { DemoBanner } from "@/components/DemoBanner";
import { formatMinorUnits } from "@/lib/money";
import { getServerSession } from "@/lib/session";

interface StatementRow {
  id: string;
  reference: string;
  description: string;
  amount: number;
  currency: string;
  status: string;
  postedAt: string;
}

const DEMO_STATEMENTS: StatementRow[] = [
  { id: "st-1", reference: "TXN-DEMO-001", description: "Initial Funding (Demo Fixture)", amount: 15000000, currency: "IDR", status: "COMPLETED", postedAt: "2026-12-28" },
  { id: "st-2", reference: "TXN-DEMO-002", description: "Internal Transfer (Demo Fixture)", amount: -1500000, currency: "IDR", status: "COMPLETED", postedAt: "2026-12-29" },
  { id: "st-3", reference: "TXN-DEMO-003", description: "PLN Bill Payment (Demo Fixture)", amount: -1000000, currency: "IDR", status: "COMPLETED", postedAt: "2026-12-30" },
];

export default async function StatementsPage() {
  const session = await getServerSession();
  const isDemo = !session || session.isDemoMode;

  return (
    <div>
      <h1 className="mb-4 text-2xl font-bold text-navy">Account Statements</h1>
      <DemoBanner visible={isDemo} />
      <DataTable
        rows={DEMO_STATEMENTS}
        statuses={["COMPLETED", "PENDING", "REVERSED"]}
        searchAccessor={(r) => `${r.reference} ${r.description}`}
        columns={[
          { key: "ref", header: "Reference", render: (r) => <span className="font-mono text-xs">{r.reference}</span> },
          { key: "desc", header: "Description", render: (r) => r.description },
          { key: "amt", header: "Amount", render: (r) => <span className="font-semibold text-navy">{formatMinorUnits(r.amount, r.currency)}</span> },
          { key: "status", header: "Status", render: (r) => r.status },
          { key: "date", header: "Posted At", render: (r) => r.postedAt },
        ]}
      />
    </div>
  );
}
