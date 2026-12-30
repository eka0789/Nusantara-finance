import { NextResponse } from "next/server";
import { signSessionPayload } from "@/lib/cookie-sign";
import { MERCHANT_PERMISSIONS, MERCHANT_PERMS_COOKIE, MERCHANT_SESSION_COOKIE } from "@/lib/session";

const API_BASE = process.env.API_BASE_URL ?? "http://127.0.0.1:18080";

export async function POST(req: Request) {
  const body = (await req.json()) as { email?: string; password?: string; demo?: boolean };
  const email = (body.email ?? "").trim();
  if (!email) return NextResponse.json({ error: "Email is required." }, { status: 400 });

  let token = "";
  if (body.demo) {
    if (process.env.NODE_ENV === "production") {
      return NextResponse.json({ error: "Demo authentication is disabled in production." }, { status: 403 });
    }
    token = `demo-merchant-${Date.now()}`;
  } else {
    try {
      const resp = await fetch(`${API_BASE}/api/v1/identity/login`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ email, password: body.password ?? "" }),
      });
      if (!resp.ok) return NextResponse.json({ error: "Invalid merchant credentials." }, { status: 401 });
      const ok = (await resp.json()) as { data?: { accessToken?: string } };
      if (!ok.data?.accessToken) {
        return NextResponse.json({ error: "Identity service returned an incomplete session response." }, { status: 502 });
      }
      token = ok.data.accessToken;
    } catch {
      return NextResponse.json(
        { error: "Backend unreachable. Use Demo Fixture sign-in for local preview." },
        { status: 503 }
      );
    }
  }

  const res = NextResponse.json({ ok: true });
  const opts = {
    httpOnly: true,
    sameSite: "lax" as const,
    secure: process.env.NODE_ENV === "production",
    path: "/",
    maxAge: 60 * 60 * 8,
  };
  const permsStr = MERCHANT_PERMISSIONS.join(",");
  const merchantCode = body.demo ? "MRC-DEMO-01" : "MRC-PENDING";
  const sig = await signSessionPayload(`${token}|${permsStr}|${email}|${merchantCode}`);
  res.cookies.set(MERCHANT_SESSION_COOKIE, token, opts);
  res.cookies.set(MERCHANT_PERMS_COOKIE, permsStr, opts);
  res.cookies.set("nf_merchant_email", email, opts);
  res.cookies.set("nf_merchant_code", merchantCode, opts);
  res.cookies.set("nf_merchant_sig", sig, opts);
  return res;
}
