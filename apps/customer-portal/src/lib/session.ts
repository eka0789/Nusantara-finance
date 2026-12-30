import { cookies } from "next/headers";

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
  const permsRaw = store.get(PERMS_COOKIE)?.value;
  const permissions = permsRaw ? permsRaw.split(",").filter(Boolean) : CUSTOMER_DEFAULT_PERMISSIONS;
  return {
    authenticated: true,
    email: store.get("nf_customer_email")?.value ?? "customer@nusantara.test",
    accessToken: token,
    permissions,
    isDemoMode: token.startsWith("demo-fixture-"),
  };
}
