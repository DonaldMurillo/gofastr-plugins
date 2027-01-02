// Deterministic duration-balanced spec sharding for CI.
//
// Playwright's built-in --shard=k/N splits alphabetically by test count, which
// puts nine heavy plugin suites into shard 4/4 while earlier shards sit idle.
// This helper discovers desktop specs under tests/ (excluding mobile, shots,
// and loadprofile, matching playwright.config.ts), enforces disjoint shard
// placement for specs that share server-side demo state, bin-packs them across
// N shards by per-engine measured duration (LPT greedy, default 20s WK / 8s Cr
// for new files), and prints the relative test paths assigned to shard k.
//
// Usage:
//   node shard.mjs <shard>/<total> [--engine=webkit|chromium]
//
// Environment:
//   E2E_ENGINE   "webkit" (default) or "chromium" (overridden by --engine)
//   E2E_SPECS    optional comma/space/newline-separated subset of spec files
//                (basename or tests/<basename>) for scoped PR runs.
import { readdirSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";

const EXCLUDE = /(?:mobile|shots|loadprofile)/;

// Measured seconds per engine (post-optimization CI averages). Newly added spec
// files use the engine default and are included automatically.
const WEIGHTS = {
  webkit: {
    "editor-trusted-journeys.spec.ts": 71,
    "editor-sandboxed-journeys.spec.ts": 64,
    "imageedit-journeys.spec.ts": 45,
    "a11y.spec.ts": 40,
    "datagrid-journeys.spec.ts": 38,
    "pdf-journeys.spec.ts": 34,
    "whiteboard-journeys.spec.ts": 31,
    "geomap-journeys.spec.ts": 28,
    "blogapp-journeys.spec.ts": 26,
    "monaco-journeys.spec.ts": 23,
    "calendar-journeys.spec.ts": 22,
    "logstream-journeys.spec.ts": 20,
    "formbuilder-journeys.spec.ts": 16,
    "genui-journeys.spec.ts": 16,
    "blogsite-journeys.spec.ts": 14,
    "tour-journeys.spec.ts": 13,
    "sqlnotebook-journeys.spec.ts": 12,
    "gallery-journeys.spec.ts": 11,
    "chart-journeys.spec.ts": 10,
    "scanner-journeys.spec.ts": 9,
    "mermaid-journeys.spec.ts": 7,
  },
  chromium: {
    "editor-trusted-journeys.spec.ts": 24,
    "editor-sandboxed-journeys.spec.ts": 22,
    "geomap-journeys.spec.ts": 20,
    "a11y.spec.ts": 18,
    "imageedit-journeys.spec.ts": 16,
    "whiteboard-journeys.spec.ts": 14,
    "datagrid-journeys.spec.ts": 13,
    "pdf-journeys.spec.ts": 13,
    "blogapp-journeys.spec.ts": 11,
    "logstream-journeys.spec.ts": 10,
    "calendar-journeys.spec.ts": 9,
    "monaco-journeys.spec.ts": 9,
    "formbuilder-journeys.spec.ts": 7,
    "genui-journeys.spec.ts": 7,
    "blogsite-journeys.spec.ts": 6,
    "tour-journeys.spec.ts": 6,
    "sqlnotebook-journeys.spec.ts": 5,
    "gallery-journeys.spec.ts": 5,
    "chart-journeys.spec.ts": 4,
    "scanner-journeys.spec.ts": 4,
    "mermaid-journeys.spec.ts": 3,
  },
};

const DEFAULT_WEIGHT = { webkit: 20, chromium: 8 };

// Specs that mutate shared server-side state (richtext docId:"demo") must land
// in distinct shards whenever total >= 2 so multi-worker runs never race.
// Listed in priority order: editor-trusted and editor-sandboxed both use
// docId:"demo"; a11y uses its own docId:"a11y" and is still separated when
// total >= 3 as defense in depth.
const DISJOINT_GROUPS = [
  [
    "editor-trusted-journeys.spec.ts",
    "editor-sandboxed-journeys.spec.ts",
    "a11y.spec.ts",
  ],
];

const args = process.argv.slice(2);
let shardArg = "";
let engine = (process.env.E2E_ENGINE || "webkit").toLowerCase();

for (const a of args) {
  if (a.startsWith("--engine=")) {
    engine = a.slice("--engine=".length).toLowerCase();
  } else if (!shardArg) {
    shardArg = a;
  } else {
    console.error(`unexpected argument: ${a}`);
    process.exit(2);
  }
}

const match = /^(\d+)\/(\d+)$/.exec(shardArg);
if (!match) {
  console.error("usage: node shard.mjs <shard>/<total> [--engine=webkit|chromium] (1-indexed)");
  process.exit(2);
}
const shard = Number(match[1]);
const total = Number(match[2]);
if (shard < 1 || total < 1 || shard > total) {
  console.error(`invalid shard ${shardArg}`);
  process.exit(2);
}
if (!(engine in WEIGHTS)) {
  console.error(`unknown engine ${engine} (expected webkit or chromium)`);
  process.exit(2);
}

const weights = WEIGHTS[engine];
const fallbackWeight = DEFAULT_WEIGHT[engine];
const weightOf = (f) => weights[f] ?? fallbackWeight;

const testsDir = join(dirname(fileURLToPath(import.meta.url)), "tests");
const discovered = readdirSync(testsDir).filter((f) => f.endsWith(".spec.ts") && !EXCLUDE.test(f));
const discoveredSet = new Set(discovered);

let selected = discovered;
const rawSubset = (process.env.E2E_SPECS || "").trim();
if (rawSubset) {
  const requested = rawSubset
    .split(/[\s,]+/)
    .map((s) => s.trim().replace(/^tests\//, ""))
    .filter(Boolean);
  const unknown = requested.filter((f) => !discoveredSet.has(f));
  if (unknown.length > 0) {
    console.error(`E2E_SPECS contains unknown or excluded spec(s): ${unknown.join(", ")}`);
    process.exit(2);
  }
  selected = [...new Set(requested)];
}

const selectedSet = new Set(selected);
const buckets = Array.from({ length: total }, () => ({ load: 0, files: [], groups: new Set() }));

const placed = new Set();

// First place disjoint-group members so conflicting specs land in distinct shards.
for (let gIdx = 0; gIdx < DISJOINT_GROUPS.length; gIdx++) {
  const members = DISJOINT_GROUPS[gIdx].filter((f) => selectedSet.has(f) && !placed.has(f));
  for (const f of members) {
    let bestIdx = -1;
    for (let i = 0; i < buckets.length; i++) {
      if (buckets[i].groups.has(gIdx)) continue;
      if (bestIdx === -1 || buckets[i].load < buckets[bestIdx].load) bestIdx = i;
    }
    if (bestIdx === -1) {
      // More members than shards; fall back to least-loaded shard.
      bestIdx = 0;
      for (let i = 1; i < buckets.length; i++) {
        if (buckets[i].load < buckets[bestIdx].load) bestIdx = i;
      }
    }
    buckets[bestIdx].files.push(`tests/${f}`);
    buckets[bestIdx].load += weightOf(f);
    buckets[bestIdx].groups.add(gIdx);
    placed.add(f);
  }
}

// Pack all remaining specs with LPT greedy.
const remaining = selected
  .filter((f) => !placed.has(f))
  .sort((a, b) => weightOf(b) - weightOf(a) || a.localeCompare(b));

for (const f of remaining) {
  let minIdx = 0;
  for (let i = 1; i < buckets.length; i++) {
    if (buckets[i].load < buckets[minIdx].load) minIdx = i;
  }
  buckets[minIdx].files.push(`tests/${f}`);
  buckets[minIdx].load += weightOf(f);
}

const chosen = buckets[shard - 1].files.sort();
process.stdout.write(chosen.join("\n") + (chosen.length ? "\n" : ""));
