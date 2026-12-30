import { NextResponse } from "next/server";
import { signSessionPayload } from "@/lib/cookie-sign";
import {
  ADMIN_PERMS_COOKIE,
  ADMIN_ROLE_COOKIE,
  ADMIN_SESSION_COOKIE,
  ROLE_PERMISSION_PROFILES,
} from "@/lib/session";

const API_BASE = process.env.API_BASE_URL ?? "http://127.0.0.1:18080";

export async function POST(req: Request) {
  const body = (await req.json()) as {
    email?: string;
    password?: string;
    role?: string;
    demo?: boolean;
  };
  const email = (body.email ?? "").trim();
  if (!email) {
    return NextResponse.json({ error: "Email is required." }, { status: 400 });
  }

  let token = "";
  let role = "AUDITOR";
  if (body.demo) {
    if (process.env.NODE_ENV === "production") {
      return NextResponse.json({ error: "Demo authentication is disabled in production." }, { status: 403 });
    }
    role = ROLE_PERMISSION_PROFILES[body.role ?? ""] ? (body.role as string) : "AUDITOR";
    token = `demo-admin-${Date.now()}`;
  } else {
    try {
      const resp = await fetch(`${API_BASE}/api/v1/identity/login`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ email, password: body.password ?? "" }),
      });
      if (!resp.ok) {
        return NextResponse.json({ error: "Invalid administrator credentials." }, { status: 401 });
      }
      const ok = (await resp.json()) as { data?: { accessToken?: string; role?: string } };
      if (!ok.data?.accessToken) {
        return NextResponse.json({ error: "Identity service returned an incomplete session response." }, { status: 502 });
      }
      token = ok.data.accessToken;
      // Never trust client-supplied role on real logins; derive strictly from backend or least-privilege fallback.
      role = ok.data.role && ROLE_PERMISSION_PROFILES[ok.data.role] ? ok.data.role : "AUDITOR";
    } catch {
      return NextResponse.json(
        { error: "Backend unreachable. Select a role and use Demo Fixture sign-in for local preview." },
        { status: 503 }
      );
    }
  }
  const perms = ROLE_PERMISSION_PROFILES[role] ?? [];

  const res = NextResponse.json({ ok: true, role });
  const opts = {
    httpOnly: true,
    sameSite: "lax" as const,
    secure: process.env.NODE_ENV === "production",
    path: "/",
    maxAge: 60 * 60 * 8,
  };
  const permsStr = perms.join(",");
  const sig = await signSessionPayload(`${token}|${role}|${permsStr}|${email}`);
  res.cookies.set(ADMIN_SESSION_COOKIE, token, opts);
  res.cookies.set(ADMIN_ROLE_COOKIE, role, opts);
  res.cookies.set(ADMIN_PERMS_COOKIE, permsStr, opts);
  res.cookies.set("nf_admin_email", email, opts);
  res.cookies.set("nf_admin_sig", sig, opts);
  return res;
}
