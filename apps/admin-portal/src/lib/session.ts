import { cookies } from "next/headers";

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
  const role = store.get(ADMIN_ROLE_COOKIE)?.value ?? "SUPER_ADMIN";
  const perms = (store.get(ADMIN_PERMS_COOKIE)?.value ?? "").split(",").filter(Boolean);
  return {
    email: store.get("nf_admin_email")?.value ?? "admin@nusantara.test",
    role,
    accessToken: token,
    permissions: perms.length > 0 ? perms : (ROLE_PERMISSION_PROFILES[role] ?? []),
    isDemoMode: token.startsWith("demo-admin-"),
  };
}
