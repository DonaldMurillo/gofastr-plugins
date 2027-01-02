// run.ts — execute one SQL text against sql.js and keep a bounded result.
// DOM-free so test/run.test.ts can drive it with the real engine.

/** Minimal surface of sql.js's Statement used by this frame. */
export interface SqlStatement {
  step(): boolean;
  get(): unknown[];
  getColumnNames(): string[];
  free(): boolean;
}

/** Minimal surface of sql.js's Database used by this frame. */
export interface SqlDatabase {
  exec(sql: string): { columns: string[]; values: unknown[][] }[];
  iterateStatements(sql: string): Iterator<SqlStatement>;
  run(sql: string): void;
  close(): void;
}

export interface RunResult {
  columns: string[];
  rows: unknown[][];
  truncated: boolean;
}

/**
 * Run every statement and return the LAST one that yielded rows, capped at
 * maxRows (a 0-row SELECT and DDL leave columns empty, as db.exec() does).
 * Throws the SQL error of the first statement that fails; later ones do not run.
 */
export function runStatements(db: SqlDatabase, sql: string, maxRows: number): RunResult {
  let last: RunResult = { columns: [], rows: [], truncated: false };

  // SQLite applies some PRAGMAs while PREPARING them, and the cleanup below
  // prepares what follows a failed statement. exec() needs no such cleanup.
  if (/\bpragma\b/i.test(sql)) {
    for (const set of db.exec(sql)) {
      last = {
        columns: set.columns.map(String),
        rows: set.values.slice(0, maxRows),
        truncated: set.values.length > maxRows,
      };
    }
    return last;
  }

  const statements = db.iterateStatements(sql);
  for (let next = statements.next(); !next.done; next = statements.next()) {
    try {
      last = stepStatement(next.value, maxRows) ?? last;
    } catch (err) {
      drain(statements);
      throw err;
    }
  }
  return last;
}

/**
 * Keep at most maxRows rows, so a huge result cannot fill the heap, but step to
 * the end: a later row can still fail, and then the next statement must not run.
 */
function stepStatement(stmt: SqlStatement, maxRows: number): RunResult | null {
  let columns: string[] | null = null;
  const rows: unknown[][] = [];
  let truncated = false;
  while (stmt.step()) {
    columns ??= stmt.getColumnNames().map(String);
    if (rows.length < maxRows) rows.push(stmt.get());
    else truncated = true;
  }
  return columns && { columns, rows, truncated };
}

/**
 * sql.js frees the iterator's copy of the SQL text only when iteration ends; it
 * has no return(). next() frees the current statement and prepares the following
 * one without running it, so walk to the end (or to a syntax error, which also
 * ends it).
 */
function drain(statements: Iterator<SqlStatement>): void {
  try {
    while (!statements.next().done);
  } catch {
    // The statement's own error is the one to report.
  }
}
