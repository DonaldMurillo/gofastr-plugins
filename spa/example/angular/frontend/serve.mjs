import { spawn } from "node:child_process";
import { fileURLToPath } from "node:url";

const url = new URL(process.env.GOFASTR_NODE_DEV_URL ?? "http://127.0.0.1:5173");
const ng = fileURLToPath(new URL("node_modules/@angular/cli/bin/ng.js", import.meta.url));
const host = url.hostname.replace(/^\[|\]$/g, "");
const child = spawn(process.execPath, [ng, "serve", "--host", host, "--port", url.port || "80"], { stdio: "inherit" });

child.on("error", (err) => { console.error(err); process.exitCode = 1; });
child.on("exit", (code) => { process.exitCode = code ?? 1; });
