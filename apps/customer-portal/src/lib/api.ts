import crypto from "crypto";

const API_BASE = process.env.API_BASE_URL ?? "http://127.0.0.1:18080";

export interface ApiResult<T> {
  data: T;
  isDemoFixture: boolean;
  error?: string;
}

export async function apiFetch<T>(
  path: string,
  options: {
    method?: string;
    token?: string;
    body?: unknown;
    idempotent?: boolean;
    demoFallback: T;
  }
): Promise<ApiResult<T>> {
  if (!options.token || options.token.startsWith("demo-fixture-")) {
    return { data: options.demoFallback, isDemoFixture: true };
  }
  try {
    const headers: Record<string, string> = {
      Accept: "application/json",
      "Content-Type": "application/json",
      Authorization: `Bearer ${options.token}`,
    };
    if (options.idempotent) {
      headers["Idempotency-Key"] = crypto.randomUUID();
    }
    const resp = await fetch(`${API_BASE}${path}`, {
      method: options.method ?? "GET",
      headers,
      body: options.body ? JSON.stringify(options.body) : undefined,
      cache: "no-store",
    });
    const json = (await resp.json()) as { data?: T; error?: { message?: string } };
    if (!resp.ok) {
      return {
        data: options.demoFallback,
        isDemoFixture: true,
        error: json.error?.message ?? `HTTP ${resp.status}`,
      };
    }
    return { data: (json.data as T) ?? options.demoFallback, isDemoFixture: false };
  } catch {
    return { data: options.demoFallback, isDemoFixture: true };
  }
}
