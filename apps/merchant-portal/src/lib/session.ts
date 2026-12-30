import { cookies } from "next/headers";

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
  const perms = (store.get(MERCHANT_PERMS_COOKIE)?.value ?? "").split(",").filter(Boolean);
  return {
    email: store.get("nf_merchant_email")?.value ?? "merchant@nusantara.test",
    merchantCode: store.get("nf_merchant_code")?.value ?? "MRC-DEMO-01",
    accessToken: token,
    permissions: perms.length > 0 ? perms : MERCHANT_PERMISSIONS,
    isDemoMode: token.startsWith("demo-merchant-"),
  };
}
