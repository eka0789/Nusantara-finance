import { NextResponse } from "next/server";
import type { NextRequest } from "next/server";

const PUBLIC_PATHS = ["/login", "/unauthorized", "/api/auth/login", "/api/auth/logout"];

/** Server-side route-to-permission enforcement table. */
const ROUTE_PERMISSIONS: Record<string, string> = {
  "/customers": "customer.read.support",
  "/kyc": "kyc.review",
  "/accounts": "account.read",
  "/transactions": "transaction.read",
  "/merchants": "merchant.read",
  "/settlement": "settlement.manage",
  "/reconciliation": "reconciliation.manage",
  "/risk": "risk.cases.investigate",
  "/compliance": "compliance.aml.review",
  "/rbac": "identity.roles.assign",
  "/audit": "audit.read",
  "/settings": "admin.manage",
};

export function middleware(req: NextRequest) {
  const { pathname } = req.nextUrl;
  if (
    pathname.startsWith("/_next") ||
    pathname.startsWith("/favicon") ||
    PUBLIC_PATHS.some((p) => pathname.startsWith(p))
  ) {
    return NextResponse.next();
  }

  const token = req.cookies.get("nf_admin_session")?.value;
  if (!token) {
    return NextResponse.redirect(new URL("/login", req.url));
  }

  const perms = new Set((req.cookies.get("nf_admin_perms")?.value ?? "").split(",").filter(Boolean));
  for (const [prefix, requiredPerm] of Object.entries(ROUTE_PERMISSIONS)) {
    if (pathname === prefix || pathname.startsWith(`${prefix}/`)) {
      if (!perms.has(requiredPerm)) {
        return NextResponse.redirect(new URL("/unauthorized", req.url));
      }
    }
  }
  return NextResponse.next();
}

export const config = {
  matcher: ["/((?!_next/static|_next/image|favicon.ico).*)"],
};
