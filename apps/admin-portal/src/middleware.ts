import { NextResponse } from "next/server";
import type { NextRequest } from "next/server";
import { verifySessionPayload } from "@/lib/cookie-sign";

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

export async function middleware(req: NextRequest) {
  const { pathname } = req.nextUrl;

  // CSRF Origin / Sec-Fetch-Site check for all state-changing API routes.
  if (pathname.startsWith("/api/") && !["GET", "HEAD", "OPTIONS"].includes(req.method)) {
    const origin = req.headers.get("origin");
    const fetchSite = req.headers.get("sec-fetch-site");
    if (origin && origin !== req.nextUrl.origin) {
      return NextResponse.json({ error: "Cross-site request rejected." }, { status: 403 });
    }
    if (fetchSite && fetchSite !== "same-origin" && fetchSite !== "none") {
      return NextResponse.json({ error: "Cross-site request rejected." }, { status: 403 });
    }
  }

  if (
    pathname.startsWith("/_next") ||
    pathname.startsWith("/favicon") ||
    PUBLIC_PATHS.some((p) => pathname.startsWith(p))
  ) {
    return NextResponse.next();
  }

  const token = req.cookies.get("nf_admin_session")?.value ?? "";
  const role = req.cookies.get("nf_admin_role")?.value ?? "";
  const permsRaw = req.cookies.get("nf_admin_perms")?.value ?? "";
  const email = req.cookies.get("nf_admin_email")?.value ?? "";
  const sig = req.cookies.get("nf_admin_sig")?.value;

  if (!token || !role || !(await verifySessionPayload(`${token}|${role}|${permsRaw}|${email}`, sig))) {
    return NextResponse.redirect(new URL("/login", req.url));
  }

  const perms = new Set(permsRaw.split(",").filter(Boolean));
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
