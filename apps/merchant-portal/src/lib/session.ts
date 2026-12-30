import { cookies } from "next/headers";
import { verifySessionPayload } from "@/lib/cookie-sign";

export const MERCHANT_SESSION_COOKIE = "nf_merchant_session";
export const MERCHANT_PERMS_COOKIE = "nf_merchant_perms";

export const MERCHANT_PERMISSIONS = [
  "merchant.read",
  "merchant.collect",
  "merchant.manage",
  "payment.create",
  "transaction.read",
];

export interface MerchantSession {
  email: string;
  merchantCode: string;
  accessToken: string;
  permissions: string[];
  isDemoMode: boolean;
}

export async function getMerchantSession(): Promise<MerchantSession | null> {
  const store = await cookies();
  const token = store.get(MERCHANT_SESSION_COOKIE)?.value;
  if (!token) return null;
  const isDemoMode = token.startsWith("demo-merchant-");
  if (isDemoMode && process.env.NODE_ENV === "production") return null;
  const permsRaw = store.get(MERCHANT_PERMS_COOKIE)?.value ?? "";
  const email = store.get("nf_merchant_email")?.value ?? "";
  const merchantCode = store.get("nf_merchant_code")?.value ?? "";
  const sig = store.get("nf_merchant_sig")?.value;
  if (!(await verifySessionPayload(`${token}|${permsRaw}|${email}|${merchantCode}`, sig))) {
    return null;
  }
  return {
    email,
    merchantCode,
    accessToken: token,
    permissions: permsRaw.split(",").filter(Boolean),
    isDemoMode,
  };
}
