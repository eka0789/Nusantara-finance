import { NextResponse } from "next/server";
import { ADMIN_PERMS_COOKIE, ADMIN_ROLE_COOKIE, ADMIN_SESSION_COOKIE } from "@/lib/session";

export async function POST() {
  const res = NextResponse.json({ ok: true });
  res.cookies.delete(ADMIN_SESSION_COOKIE);
  res.cookies.delete(ADMIN_PERMS_COOKIE);
  res.cookies.delete(ADMIN_ROLE_COOKIE);
  res.cookies.delete("nf_admin_email");
  return res;
}
