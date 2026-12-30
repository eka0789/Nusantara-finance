import { NextResponse } from "next/server";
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
  const role = ROLE_PERMISSION_PROFILES[body.role ?? ""] ? (body.role as string) : "SUPER_ADMIN";
  const perms = ROLE_PERMISSION_PROFILES[role];

  if (!email) {
    return NextResponse.json({ error: "Email is required." }, { status: 400 });
  }

  let token = `demo-admin-${Date.now()}`;
  if (!body.demo) {
    try {
      const resp = await fetch(`${API_BASE}/api/v1/identity/login`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ email, password: body.password ?? "" }),
      });
      if (!resp.ok) {
        return NextResponse.json({ error: "Invalid administrator credentials." }, { status: 401 });
      }
      const ok = (await resp.json()) as { data?: { accessToken?: string } };
      if (ok.data?.accessToken) token = ok.data.accessToken;
    } catch {
      return NextResponse.json(
        { error: "Backend unreachable. Select a role and use Demo Fixture sign-in for local preview." },
        { status: 503 }
      );
    }
  }

  const res = NextResponse.json({ ok: true, role });
  const opts = {
    httpOnly: true,
    sameSite: "lax" as const,
    secure: process.env.NODE_ENV === "production",
    path: "/",
    maxAge: 60 * 60 * 8,
  };
  res.cookies.set(ADMIN_SESSION_COOKIE, token, opts);
  res.cookies.set(ADMIN_ROLE_COOKIE, role, opts);
  res.cookies.set(ADMIN_PERMS_COOKIE, perms.join(","), opts);
  res.cookies.set("nf_admin_email", email, opts);
  return res;
}
