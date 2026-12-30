import { cookies } from "next/headers";
import { verifySessionPayload } from "@/lib/cookie-sign";

export const ADMIN_SESSION_COOKIE = "nf_admin_session";
export const ADMIN_PERMS_COOKIE = "nf_admin_perms";
export const ADMIN_ROLE_COOKIE = "nf_admin_role";

export const ROLE_PERMISSION_PROFILES: Record<string, string[]> = {
  SUPER_ADMIN: [
    "finance.read", "customer.read.support", "kyc.review", "account.read", "transaction.read",
    "merchant.read", "settlement.manage", "reconciliation.manage", "risk.cases.investigate",
    "compliance.aml.review", "identity.roles.assign", "audit.read", "admin.manage",
  ],
  COMPLIANCE_OFFICER: [
    "finance.read", "customer.read.support", "kyc.review", "risk.cases.investigate",
    "compliance.aml.review", "audit.read",
  ],
  OPERATIONS: [
    "finance.read", "account.read", "transaction.read", "merchant.read",
    "settlement.manage", "reconciliation.manage",
  ],
  AUDITOR: ["finance.read", "account.read", "transaction.read", "audit.read"],
};

export interface AdminSession {
  email: string;
  role: string;
  accessToken: string;
  permissions: string[];
  isDemoMode: boolean;
}

export async function getAdminSession(): Promise<AdminSession | null> {
  const store = await cookies();
  const token = store.get(ADMIN_SESSION_COOKIE)?.value;
  if (!token) return null;
  const isDemoMode = token.startsWith("demo-admin-");
  if (isDemoMode && process.env.NODE_ENV === "production") return null;
  const role = store.get(ADMIN_ROLE_COOKIE)?.value ?? "";
  if (!role || !ROLE_PERMISSION_PROFILES[role]) return null;
  const permsRaw = store.get(ADMIN_PERMS_COOKIE)?.value ?? "";
  const email = store.get("nf_admin_email")?.value ?? "";
  const sig = store.get("nf_admin_sig")?.value;
  if (!(await verifySessionPayload(`${token}|${role}|${permsRaw}|${email}`, sig))) {
    return null;
  }
  return {
    email,
    role,
    accessToken: token,
    permissions: permsRaw.split(",").filter(Boolean),
    isDemoMode,
  };
}
