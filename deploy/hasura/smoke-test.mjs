#!/usr/bin/env node
// End-to-end smoke test for the live Hasura GraphQL layer.
//
// Preconditions: the local stack is running with the hasura profile
//   docker compose --profile hasura up -d --build --wait
// and metadata has been applied (the hasura-metadata job does this).
//
// The script talks to Hasura over HTTP only as a client would (Actions and
// GraphQL with client JWTs); docker compose exec is used solely to seed
// fixtures and read the event-trigger receipt table, mirroring what the Go
// services would write. It is safe to re-run: every fixture uses fresh
// identifiers and is cleaned up at the end.

import { execFileSync } from "node:child_process";
import crypto from "node:crypto";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const HERE = path.dirname(fileURLToPath(import.meta.url));
const REPO = path.resolve(HERE, "..", "..");

function loadEnv() {
  const file = path.join(REPO, ".env");
  const out = {};
  if (fs.existsSync(file)) {
    for (const line of fs.readFileSync(file, "utf8").split(/\r?\n/)) {
      const m = /^([A-Z0-9_]+)=(.*)$/.exec(line);
      if (m) out[m[1]] = m[2].trim();
    }
  }
  return out;
}
const env = loadEnv();
const PORT = process.env.HASURA_PORT || env.HASURA_PORT || "18081";
const BASE = `http://127.0.0.1:${PORT}`;
const GRAPHQL = `${BASE}/v1/graphql`;
const ACTION_SECRET = process.env.HASURA_ACTION_SECRET || env.HASURA_ACTION_SECRET || "";
const EVENT_SECRET = process.env.HASURA_EVENT_SECRET || env.HASURA_EVENT_SECRET || "";
const API_PORT = process.env.API_PORT || env.API_PORT || "18080";
const API = `http://127.0.0.1:${API_PORT}`;

function psql(sql) {
  const out = execFileSync(
    "docker",
    ["compose", "exec", "-T", "postgres", "psql", "-q", "-U", "nusantara", "-d", "nusantara_finance", "-v", "ON_ERROR_STOP=1", "-At", "-F", "|", "-c", sql],
    { cwd: REPO, encoding: "utf8" },
  );
  return out.trim();
}

let checks = 0;
function ok(condition, message) {
  checks += 1;
  if (!condition) throw new Error(`ASSERTION FAILED: ${message}`);
  console.log(`  ok ${checks} - ${message}`);
}
function uuid() {
  return crypto.randomUUID();
}
function assertUuid(value, label) {
  if (!/^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(value || "")) {
    throw new Error(`${label} is not a uuid: ${value}`);
  }
  return value;
}

async function gql(query, { variables, token, role } = {}) {
  const headers = { "content-type": "application/json" };
  if (token) headers.authorization = `Bearer ${token}`;
  if (role) headers["x-hasura-role"] = role;
  const res = await fetch(GRAPHQL, { method: "POST", headers, body: JSON.stringify({ query, variables }) });
  const text = await res.text();
  let body;
  try {
    body = JSON.parse(text);
  } catch {
    body = { raw: text };
  }
  return { status: res.status, body };
}
function firstError(res) {
  return (res.body.errors && res.body.errors[0]) || null;
}
function expectNoErrors(res, label) {
  if (res.body.errors) throw new Error(`${label} failed: ${JSON.stringify(res.body.errors)}`);
  return res.body.data;
}

const created = { users: [], accounts: [], events: [] };

async function registerAndLogin(label) {
  const email = `hasura-smoke-${label}-${uuid().slice(0, 8)}@example.com`;
  const password = "Hasura-smoke-password-12345!";
  const reg = await gql(
    `mutation($input: RegisterInput!) { register(input: $input) { id email status mfaEnabled } }`,
    { variables: { input: { email, password } } },
  );
  const regData = expectNoErrors(reg, "register action");
  ok(regData.register.email === email && regData.register.status === "active", `anonymous Action register(${label}) returned an active user`);
  const userId = assertUuid(regData.register.id, "registered user id");
  created.users.push(userId);

  const login = await gql(
    `mutation($input: LoginInput!) { login(input: $input) { accessToken refreshToken tokenType expiresIn sessionId } }`,
    { variables: { input: { email, password, deviceLabel: `smoke-${label}` } } },
  );
  const loginData = expectNoErrors(login, "login action");
  ok(!!loginData.login.accessToken && !!loginData.login.sessionId, `anonymous Action login(${label}) returned a session token pair`);
  return { email, password, userId, token: loginData.login.accessToken, sessionId: loginData.login.sessionId };
}

function seedProfile(userId) {
  psql(
    `INSERT INTO customers.profiles(user_id, full_name_ciphertext, date_of_birth_ciphertext, identity_number_ciphertext, identity_number_hash, identity_number_last4, kyc_status) ` +
      `VALUES ('${userId}'::uuid, '\\x00'::bytea, '\\x00'::bytea, '\\x00'::bytea, '\\x00'::bytea, '0000', 'DRAFT')`,
  );
}
function seedAccount(userId, tag) {
  const number = `SMOKE${tag}${uuid().replace(/-/g, "").slice(0, 20).toUpperCase()}`;
  const id = psql(
    `INSERT INTO accounts.accounts(account_number, owner_user_id, account_type, currency, status) VALUES ('${number}', '${userId}'::uuid, 'PERSONAL', 'IDR', 'ACTIVE') RETURNING id`,
  );
  created.accounts.push(assertUuid(id, "seeded account id"));
  return id;
}
function seedOutbox() {
  const aggregate = `smoke-${uuid()}`;
  const id = psql(
    `INSERT INTO platform.outbox_events(aggregate_type, aggregate_id, event_type, payload) VALUES ('smoke_test', '${aggregate}', 'smoke.event.created', '{"source":"smoke-test"}'::jsonb) RETURNING event_id`,
  );
  const eventId = assertUuid(id, "outbox event id");
  created.events.push(eventId);
  return { eventId, aggregate };
}
function cleanup() {
  try {
    if (created.events.length) {
      psql(`DELETE FROM platform.event_trigger_deliveries WHERE event_id IN (${created.events.map((e) => `'${e}'::uuid`).join(",")})`);
      psql(`DELETE FROM platform.outbox_events WHERE event_id IN (${created.events.map((e) => `'${e}'::uuid`).join(",")})`);
    }
    if (created.accounts.length) {
      psql(`DELETE FROM accounts.accounts WHERE id IN (${created.accounts.map((e) => `'${e}'::uuid`).join(",")})`);
    }
    if (created.users.length) {
      // Test users are intentionally not deleted: audit.events is append-only
      // and references the actor, so the audit trail (and the user row it
      // protects) is retained by design. Every test user uses a fresh email.
      const ids = created.users.map((e) => `'${e}'::uuid`).join(",");
      psql(`DELETE FROM identity.user_roles WHERE user_id IN (${ids})`);
      psql(`DELETE FROM customers.profiles WHERE user_id IN (${ids})`);
      psql(`DELETE FROM identity.sessions WHERE user_id IN (${ids})`);
    }
  } catch (err) {
    console.error("cleanup warning:", err.message);
  }
}

async function main() {
  console.log(`Hasura smoke test against ${BASE}`);
  const health = await fetch(`${BASE}/healthz`);
  ok(health.status === 200, "Hasura /healthz responds 200");

  console.log("Auth hook and anonymous Actions");
  const anon = await gql(`{ __typename }`);
  ok(!!expectNoErrors(anon, "anonymous introspection").__typename, "anonymous GraphQL requests are accepted");
  const anonTables = await gql(`{ accounts_accounts { id } }`);
  ok(!!firstError(anonTables), "anonymous role cannot read tracked tables");

  const a = await registerAndLogin("a");
  const b = await registerAndLogin("b");

  const badToken = await gql(`{ accounts_accounts { id } }`, { token: "not-a-real-token" });
  ok(!!firstError(badToken), "an invalid bearer token is rejected");

  console.log("Row-level isolation for the customer role");
  seedProfile(a.userId);
  const accA = seedAccount(a.userId, "A");
  const accB = seedAccount(b.userId, "B");

  const profilesA = expectNoErrors(await gql(`{ customers_profiles { user_id kyc_status } }`, { token: a.token }), "customer A profiles");
  ok(profilesA.customers_profiles.length === 1 && profilesA.customers_profiles[0].user_id === a.userId, "customer A sees only their own profile row");
  const profilesB = expectNoErrors(await gql(`{ customers_profiles { user_id kyc_status } }`, { token: b.token }), "customer B profiles");
  ok(profilesB.customers_profiles.length === 0, "customer B does not see customer A's profile");

  const accountsA = expectNoErrors(await gql(`{ accounts_accounts { id owner_user_id } }`, { token: a.token }), "customer A accounts");
  ok(accountsA.accounts_accounts.length === 1 && accountsA.accounts_accounts[0].id === accA, "customer A sees only their own account");
  const accountsB = expectNoErrors(await gql(`{ accounts_accounts { id owner_user_id } }`, { token: b.token }), "customer B accounts");
  ok(accountsB.accounts_accounts.length === 1 && accountsB.accounts_accounts[0].id === accB, "customer B sees only their own account");

  console.log("Column-level and table-level permissions");
  const pii = await gql(`{ customers_profiles { full_name_ciphertext } }`, { token: a.token });
  ok(!!firstError(pii), "customer cannot select encrypted PII columns");
  const passwordHash = await gql(`{ identity_users { password_hash } }`, { token: a.token });
  ok(!!firstError(passwordHash), "identity.users is not exposed to customers");
  const outbox = await gql(`{ platform_outbox_events { id } }`, { token: a.token });
  ok(!!firstError(outbox), "platform.outbox_events is not exposed to customers");

  console.log("Multi-role session variables (default role stays least-privileged)");
  psql(`INSERT INTO identity.user_roles(user_id, role_id) SELECT '${a.userId}'::uuid, id FROM identity.roles WHERE code='OPERATIONS' ON CONFLICT DO NOTHING`);
  const stillCustomer = expectNoErrors(await gql(`{ accounts_accounts { id } }`, { token: a.token }), "default-role accounts query");
  ok(stillCustomer.accounts_accounts.length === 1, "without x-hasura-role a multi-role user still gets the customer scope");
  const asOperations = expectNoErrors(await gql(`{ accounts_accounts { id } }`, { token: a.token, role: "operations" }), "operations-role accounts query");
  ok(asOperations.accounts_accounts.length >= 2, "x-hasura-role: operations uses the staff permission and sees all accounts");
  ok(!!firstError(await gql(`{ platform_outbox_events { id } }`, { token: a.token, role: "operations" })), "operations role cannot read platform.outbox_events");
  ok(!!firstError(await gql(`{ accounts_accounts { id } }`, { token: a.token, role: "super_admin" })), "a user cannot assume a role that is not in their allowed roles");

  console.log("Authenticated Actions go through the Go session and domain rules");
  const transfer = await gql(
    `mutation($input: CreateTransferInput!) { createTransfer(input: $input) { id status } }`,
    {
      token: a.token,
      variables: { input: { sourceWalletId: accA, destinationWalletId: accB, amount: 1000, idempotencyKey: `smoke-${uuid()}` } },
    },
  );
  const transferError = firstError(transfer);
  ok(!!transferError, "createTransfer rejects a transfer between non-wallet ids");
  ok(transferError.extensions && transferError.extensions.code && transferError.extensions.code !== "unauthorized" && transferError.extensions.code !== "invalid_headers", `createTransfer reached the Go domain handler (code=${transferError.extensions && transferError.extensions.code})`);
  const anonTransfer = await gql(
    `mutation($input: CreateTransferInput!) { createTransfer(input: $input) { id } }`,
    { variables: { input: { sourceWalletId: accA, destinationWalletId: accB, amount: 1000 } } },
  );
  ok(!!firstError(anonTransfer), "createTransfer is not available to the anonymous role");
  const customerAssign = await gql(
    `mutation($input: AssignRoleInput!) { assignRole(input: $input) { approvalId } }`,
    { token: a.token, variables: { input: { userId: b.userId, roleCode: "OPERATIONS" } } },
  );
  ok(!!firstError(customerAssign), "assignRole is not available to the customer role");
  const badLogin = await gql(
    `mutation($input: LoginInput!) { login(input: $input) { accessToken } }`,
    { variables: { input: { email: a.email, password: "definitely-the-wrong-password" } } },
  );
  const badLoginError = firstError(badLogin);
  ok(badLoginError && badLoginError.extensions && badLoginError.extensions.code === "invalid_credentials", "Action errors are forwarded with stable Hasura extensions.code");

  console.log("Event Trigger: outbox INSERT -> Go webhook -> delivery receipt");
  const { eventId, aggregate } = seedOutbox();
  let receipt = "";
  for (let i = 0; i < 30 && !receipt; i += 1) {
    receipt = psql(`SELECT id || '|' || aggregate_id || '|' || event_type || '|' || operation FROM platform.event_trigger_deliveries WHERE event_id = '${eventId}'::uuid AND trigger_name = 'outbox_event_created'`);
    if (!receipt) await new Promise((r) => setTimeout(r, 1000));
  }
  ok(!!receipt, "Hasura Event Trigger delivered platform.outbox_events INSERT to the Go API");
  ok(receipt.includes(`|${aggregate}|smoke.event.created|INSERT`), "delivery receipt carries aggregate and event metadata");

  console.log("Webhook secrets are enforced on the Go API");
  const goNoSecret = await fetch(`${API}/internal/hasura/actions`, {
    method: "POST",
    headers: { "content-type": "application/json" },
    body: JSON.stringify({ action: { name: "login" }, input: {} }),
  });
  ok(goNoSecret.status === 401, "Go Action webhook rejects requests without X-Nusantara-Action-Secret");
  const goWrongEvent = await fetch(`${API}/internal/hasura/events`, {
    method: "POST",
    headers: { "content-type": "application/json", "X-Hasura-Event-Secret": ACTION_SECRET || "wrong" },
    body: "{}",
  });
  ok(goWrongEvent.status === 401, "Go Event Trigger webhook rejects the action secret as an event secret");
  ok(EVENT_SECRET !== "" && ACTION_SECRET !== "" && EVENT_SECRET !== ACTION_SECRET, "event and action secrets are configured and distinct");

  console.log(`\nAll ${checks} Hasura checks passed.`);
}

try {
  await main();
} catch (err) {
  console.error(`\nHasura smoke test FAILED: ${err.message}`);
  process.exitCode = 1;
} finally {
  cleanup();
}
