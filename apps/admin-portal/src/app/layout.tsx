import type { Metadata } from "next";
import React from "react";
import "./globals.css";

export const metadata: Metadata = {
  title: "Nusantara Finance — Enterprise Admin",
  description: "RBAC-enforced financial operations, KYC, settlement, reconciliation, risk, and AML compliance console.",
};

export default function RootLayout({ children }: { children: React.ReactNode }) {
  return (
    <html lang="en">
      <body className="antialiased">{children}</body>
    </html>
  );
}
