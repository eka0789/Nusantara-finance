import { NextResponse } from "next/server";
import { PERMS_COOKIE, SESSION_COOKIE } from "@/lib/session";

export async function POST() {
  const res = NextResponse.json({ ok: true });
  res.cookies.delete(SESSION_COOKIE);
  res.cookies.delete(PERMS_COOKIE);
  res.cookies.delete("nf_customer_email");
  return res;
}
