import { NextResponse } from "next/server";
import type { NextRequest } from "next/server";
import { verifySessionPayload } from "@/lib/cookie-sign";

const PUBLIC_PATHS = ["/login", "/api/auth/login", "/api/auth/logout"];

export async function middleware(req: NextRequest) {
  const { pathname } = req.nextUrl;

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

  const token = req.cookies.get("nf_customer_session")?.value ?? "";
  const permsRaw = req.cookies.get("nf_customer_perms")?.value ?? "";
  const email = req.cookies.get("nf_customer_email")?.value ?? "";
  const sig = req.cookies.get("nf_customer_sig")?.value;

  if (!token || !(await verifySessionPayload(`${token}|${permsRaw}|${email}`, sig))) {
    const loginUrl = new URL("/login", req.url);
    loginUrl.searchParams.set("next", pathname);
    return NextResponse.redirect(loginUrl);
  }
  return NextResponse.next();
}

export const config = {
  matcher: ["/((?!_next/static|_next/image|favicon.ico).*)"],
};
