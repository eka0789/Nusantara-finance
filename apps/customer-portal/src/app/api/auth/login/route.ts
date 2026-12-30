import { NextResponse } from "next/server";
import { signSessionPayload } from "@/lib/cookie-sign";
import { CUSTOMER_DEFAULT_PERMISSIONS, PERMS_COOKIE, SESSION_COOKIE } from "@/lib/session";

const API_BASE = process.env.API_BASE_URL ?? "http://127.0.0.1:18080";

export async function POST(req: Request) {
  const body = (await req.json()) as { email?: string; password?: string; demo?: boolean };
  const email = (body.email ?? "").trim();
  const password = body.password ?? "";

  if (!email || (!body.demo && password.length < 8)) {
    return NextResponse.json({ error: "Valid email and password are required." }, { status: 400 });
  }

  let accessToken = "";
  if (body.demo) {
    if (process.env.NODE_ENV === "production") {
      return NextResponse.json({ error: "Demo authentication is disabled in production." }, { status: 403 });
    }
    accessToken = `demo-fixture-${Date.now()}`;
  } else {
    try {
      const resp = await fetch(`${API_BASE}/api/v1/identity/login`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ email, password }),
      });
      if (!resp.ok) {
        const err = (await resp.json().catch(() => ({}))) as { error?: { message?: string } };
        return NextResponse.json({ error: err.error?.message ?? "Invalid credentials." }, { status: 401 });
      }
      const ok = (await resp.json()) as { data?: { accessToken?: string } };
      if (!ok.data?.accessToken) {
        return NextResponse.json({ error: "Identity service returned an incomplete session response." }, { status: 502 });
      }
      accessToken = ok.data.accessToken;
    } catch {
      return NextResponse.json(
        { error: "Backend API unreachable. Use 'Sign In with Demo Fixture' for local preview." },
        { status: 503 }
      );
    }
  }

  const res = NextResponse.json({ ok: true, demo: accessToken.startsWith("demo-fixture-") });
  const cookieOpts = {
    httpOnly: true,
    sameSite: "lax" as const,
    secure: process.env.NODE_ENV === "production",
    path: "/",
    maxAge: 60 * 60 * 8,
  };
  const permsStr = CUSTOMER_DEFAULT_PERMISSIONS.join(",");
  const sig = await signSessionPayload(`${accessToken}|${permsStr}|${email}`);
  res.cookies.set(SESSION_COOKIE, accessToken, cookieOpts);
  res.cookies.set(PERMS_COOKIE, permsStr, cookieOpts);
  res.cookies.set("nf_customer_email", email, cookieOpts);
  res.cookies.set("nf_customer_sig", sig, cookieOpts);
  return res;
}
