// Drives runStatements with the engine build the plugin ships.
import { test } from "node:test";
import assert from "node:assert/strict";
import { createRequire } from "node:module";
import { runStatements } from "../src/run.ts";

// Keep the engine's heap so a test can see whether an allocation was released.
let memory: WebAssembly.Memory | undefined;
const instantiate = WebAssembly.instantiate;
WebAssembly.instantiate = async (...args: Parameters<typeof instantiate>) => {
  const out = await instantiate(...args);
  memory = Object.values(out.instance.exports).find((e) => e instanceof WebAssembly.Memory);
  return out;
};
const initSqlJs = createRequire(import.meta.url)("../../assets/sql-wasm.js");
const SQL = await initSqlJs();

function open() {
  const db = new SQL.Database();
  db.run("CREATE TABLE t (id INTEGER PRIMARY KEY); INSERT INTO t VALUES (1)");
  return db;
}

const DUPLICATE = "INSERT INTO t VALUES (1)";
const count = (db: any) => db.exec("SELECT COUNT(*) FROM t")[0].values[0][0];

/** Heap growth (the engine starts with 16 MiB) after 96 runs of a text carrying 256 KiB of comment. */
function growth(sql: string): number {
  const db = open();
  const text = `/* ${"x".repeat(1 << 18)} */ ${sql}`;
  const attempt = () => assert.throws(() => runStatements(db, text, 500), /UNIQUE|syntax/);
  for (let i = 0; i < 2; i++) attempt(); // let the heap reach its working size
  const before = memory!.buffer.byteLength;
  for (let i = 0; i < 96; i++) attempt();
  return memory!.buffer.byteLength - before;
}

test("a failing statement does not leak the SQL text", () => {
  assert.equal(growth(DUPLICATE), 0);
});

test("nor does one followed by more statements, a syntax error or a PRAGMA", () => {
  assert.equal(growth(`${DUPLICATE}; SELECT 1; SELECT 2`), 0);
  assert.equal(growth(`${DUPLICATE}; SELEKT 1`), 0);
  assert.equal(growth(`${DUPLICATE}; PRAGMA recursive_triggers = ON`), 0);
});

test("statements after a failing one do not run", () => {
  const db = open();
  assert.throws(
    () => runStatements(db, `INSERT INTO t VALUES (2); ${DUPLICATE}; INSERT INTO t VALUES (3)`, 500),
    /UNIQUE/,
  );
  assert.equal(count(db), 2);

  // SQLite applies this one while preparing it, so even preparing is too much.
  const flag = () => db.exec("PRAGMA recursive_triggers")[0].values[0][0];
  const before = flag();
  assert.throws(() => runStatements(db, `${DUPLICATE}; PRAGMA recursive_triggers = ${1 - before}`, 500), /UNIQUE/);
  assert.equal(flag(), before);
});

test("the last statement that yielded rows wins, capped", () => {
  const db = open();
  const series = (n: number) =>
    `WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < ${n}) SELECT x FROM c`;
  for (const prefix of ["", "PRAGMA foreign_keys = ON; "]) {
    const capped = runStatements(db, `${prefix}SELECT 'a' AS a; ${series(5)}; SELECT 1 WHERE 0;`, 3);
    assert.deepEqual(capped, { columns: ["x"], rows: [[1], [2], [3]], truncated: true });
    assert.equal(runStatements(db, `${prefix}${series(3)}`, 3).truncated, false);
  }
  assert.deepEqual(runStatements(db, "CREATE TABLE u (id)", 3), { columns: [], rows: [], truncated: false });
});

test("an error past the row cap still fails the batch", () => {
  const db = open();
  // abs() of the smallest integer overflows, on row 8 of 10.
  const late = `WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 10)
    SELECT CASE WHEN x = 8 THEN abs(-9223372036854775807 - 1) ELSE x END FROM c`;
  assert.throws(() => runStatements(db, `${late}; INSERT INTO t VALUES (2)`, 3), /overflow/);
  assert.equal(count(db), 1);
});
