const DEV_FALLBACK_SECRET = "nf-dev-only-session-signing-secret-do-not-use-in-prod-32b";

function getSigningSecret(): string | null {
  const configured = process.env.SESSION_SIGNING_SECRET?.trim();
  if (configured && configured.length >= 32) {
    return configured;
  }
  if (process.env.NODE_ENV === "production") {
    return null;
  }
  return DEV_FALLBACK_SECRET;
}

async function hmacHex(payload: string, secret: string): Promise<string> {
  const enc = new TextEncoder();
  const key = await crypto.subtle.importKey(
    "raw",
    enc.encode(secret),
    { name: "HMAC", hash: "SHA-256" },
    false,
    ["sign"]
  );
  const sigBuf = await crypto.subtle.sign("HMAC", key, enc.encode(payload));
  return Array.from(new Uint8Array(sigBuf))
    .map((b) => b.toString(16).padStart(2, "0"))
    .join("");
}

export async function signSessionPayload(payload: string): Promise<string> {
  const secret = getSigningSecret();
  if (!secret) {
    throw new Error("SESSION_SIGNING_SECRET (>=32 chars) must be configured in production");
  }
  return hmacHex(payload, secret);
}

export async function verifySessionPayload(payload: string, sig: string | undefined): Promise<boolean> {
  if (!sig) return false;
  const secret = getSigningSecret();
  if (!secret) return false;
  const expected = await hmacHex(payload, secret);
  if (expected.length !== sig.length) return false;
  let diff = 0;
  for (let i = 0; i < expected.length; i++) {
    diff |= expected.charCodeAt(i) ^ sig.charCodeAt(i);
  }
  return diff === 0;
}
