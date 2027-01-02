#!/usr/bin/env node
// Syncs the observability configuration assets from their single source of
// truth (deploy/observability/) into the Kubernetes base and Helm chart file
// trees. Run after editing anything under deploy/observability/:
//
//   node deploy/scripts/sync-observability.mjs          # write copies
//   node deploy/scripts/sync-observability.mjs --check  # fail when out of sync (CI)
//
// Mapping:
//   otel/otel-collector-config.yaml        -> otel-collector-config.yaml
//   tempo/tempo.yaml                       -> tempo.yaml
//   loki/loki-config.yaml                  -> loki-config.yaml
//   prometheus/prometheus-k8s.yml          -> prometheus.yml
//   prometheus/alerts.yaml                 -> alerts.yaml
//   grafana/provisioning/...               -> grafana-datasources.yaml / grafana-dashboards-provider.yaml
//   grafana/dashboard-financial-core.json  -> dashboard-financial-core.json
import { mkdirSync, readFileSync, writeFileSync, existsSync, readdirSync, rmSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const root = resolve(dirname(fileURLToPath(import.meta.url)), "..", "..");
const src = join(root, "deploy", "observability");
const targets = [
  join(root, "deploy", "k8s", "base", "observability"),
  join(root, "deploy", "helm", "nusantara-finance", "files", "observability"),
];

const files = [
  ["otel/otel-collector-config.yaml", "otel-collector-config.yaml"],
  ["tempo/tempo.yaml", "tempo.yaml"],
  ["loki/loki-config.yaml", "loki-config.yaml"],
  ["prometheus/prometheus-k8s.yml", "prometheus.yml"],
  ["prometheus/alerts.yaml", "alerts.yaml"],
  ["grafana/provisioning/datasources/datasources.yaml", "grafana-datasources.yaml"],
  ["grafana/provisioning/dashboards/dashboards.yaml", "grafana-dashboards-provider.yaml"],
  ["grafana/dashboard-financial-core.json", "dashboard-financial-core.json"],
];

const check = process.argv.includes("--check");
let drift = 0;

for (const dir of targets) {
  if (!check) {
    mkdirSync(dir, { recursive: true });
  }
  for (const [from, to] of files) {
    const wanted = readFileSync(join(src, from));
    const dest = join(dir, to);
    if (check) {
      if (!existsSync(dest) || !readFileSync(dest).equals(wanted)) {
        console.error(`out of sync: ${dest} (run node deploy/scripts/sync-observability.mjs)`);
        drift++;
      }
      continue;
    }
    writeFileSync(dest, wanted);
  }
  if (!check && existsSync(dir)) {
    const expected = new Set(files.map(([, to]) => to));
    for (const name of readdirSync(dir)) {
      if (!expected.has(name)) {
        rmSync(join(dir, name), { recursive: true, force: true });
      }
    }
  }
}

if (check) {
  if (drift > 0) process.exit(1);
  console.log(`observability assets in sync (${files.length} files x ${targets.length} targets)`);
} else {
  console.log(`copied ${files.length} observability assets to ${targets.length} targets`);
}
