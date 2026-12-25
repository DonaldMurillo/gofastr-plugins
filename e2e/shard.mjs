// Deterministic duration-balanced spec sharding for CI.
//
// Playwright's built-in --shard=k/N splits alphabetically by test count, which
// puts nine heavy plugin suites into shard 4/4 while earlier shards sit idle.
// This helper discovers every desktop spec under tests/ (excluding mobile,
// shots, and loadprofile, matching playwright.config.ts), bin-packs them across
// N shards by approximate WebKit duration (LPT greedy, default 20s for new
// files), and prints the relative test paths assigned to shard k.
import { readdirSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const EXCLUDE = /(?:mobile|shots|loadprofile)/;

// Measured WebKit seconds (workers=1). Newly added spec files default to 20s
// and are automatically included without editing this file.
const WEIGHTS = {
  "geomap-journeys.spec.ts": 80,
  "editor-trusted-journeys.spec.ts": 72,
  "editor-sandboxed-journeys.spec.ts": 62,
  "datagrid-journeys.spec.ts": 54,
  "pdf-journeys.spec.ts": 44,
  "a11y.spec.ts": 40,
  "imageedit-journeys.spec.ts": 38,
  "calendar-journeys.spec.ts": 32,
  "blogapp-journeys.spec.ts": 24,
  "whiteboard-journeys.spec.ts": 22,
  "blogsite-journeys.spec.ts": 20,
  "logstream-journeys.spec.ts": 18,
  "monaco-journeys.spec.ts": 18,
  "formbuilder-journeys.spec.ts": 16,
  "tour-journeys.spec.ts": 15,
  "chart-journeys.spec.ts": 14,
  "gallery-journeys.spec.ts": 13,
  "scanner-journeys.spec.ts": 12,
  "sqlnotebook-journeys.spec.ts": 12,
  "mermaid-journeys.spec.ts": 10,
  "genui-journeys.spec.ts": 10,
};

const arg = process.argv[2] ?? "";
const match = /^(\d+)\/(\d+)$/.exec(arg);
if (!match) {
  console.error("usage: node shard.mjs <shard>/<total> (1-indexed)");
  process.exit(2);
}
const shard = Number(match[1]);
const total = Number(match[2]);
if (shard < 1 || total < 1 || shard > total) {
  console.error(`invalid shard ${arg}`);
  process.exit(2);
}

const testsDir = join(dirname(fileURLToPath(import.meta.url)), "tests");
const files = readdirSync(testsDir)
  .filter((f) => f.endsWith(".spec.ts") && !EXCLUDE.test(f))
  .sort((a, b) => (WEIGHTS[b] ?? 20) - (WEIGHTS[a] ?? 20) || a.localeCompare(b));

const buckets = Array.from({ length: total }, () => ({ load: 0, files: [] }));
for (const f of files) {
  let minIdx = 0;
  for (let i = 1; i < buckets.length; i++) {
    if (buckets[i].load < buckets[minIdx].load) minIdx = i;
  }
  buckets[minIdx].files.push(`tests/${f}`);
  buckets[minIdx].load += WEIGHTS[f] ?? 20;
}

const chosen = buckets[shard - 1].files.sort();
process.stdout.write(chosen.join("\n") + (chosen.length ? "\n" : ""));
