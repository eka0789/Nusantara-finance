import { NextResponse } from "next/server";
import { MERCHANT_PERMS_COOKIE, MERCHANT_SESSION_COOKIE } from "@/lib/session";

export async function POST() {
  const res = NextResponse.json({ ok: true });
  res.cookies.delete(MERCHANT_SESSION_COOKIE);
  res.cookies.delete(MERCHANT_PERMS_COOKIE);
  res.cookies.delete("nf_merchant_email");
  res.cookies.delete("nf_merchant_code");
  return res;
}
