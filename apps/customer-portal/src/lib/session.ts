import { cookies } from "next/headers";
import { verifySessionPayload } from "@/lib/cookie-sign";

export const SESSION_COOKIE = "nf_customer_session";
export const PERMS_COOKIE = "nf_customer_perms";

export interface SessionInfo {
  authenticated: boolean;
  email: string;
  accessToken: string;
  permissions: string[];
  isDemoMode: boolean;
}

export const CUSTOMER_DEFAULT_PERMISSIONS = [
  "account.read",
  "wallet.read",
  "transfer.create",
  "payment.create",
  "transaction.read",
  "profile.read.self",
];

export async function getServerSession(): Promise<SessionInfo | null> {
  const store = await cookies();
  const token = store.get(SESSION_COOKIE)?.value;
  if (!token) return null;
  const isDemoMode = token.startsWith("demo-fixture-");
  if (isDemoMode && process.env.NODE_ENV === "production") return null;
  const permsRaw = store.get(PERMS_COOKIE)?.value ?? "";
  const email = store.get("nf_customer_email")?.value ?? "";
  const sig = store.get("nf_customer_sig")?.value;
  if (!(await verifySessionPayload(`${token}|${permsRaw}|${email}`, sig))) {
    return null;
  }
  const permissions = permsRaw.split(",").filter(Boolean);
  return {
    authenticated: true,
    email,
    accessToken: token,
    permissions,
    isDemoMode,
  };
}
