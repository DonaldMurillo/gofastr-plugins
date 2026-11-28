import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import { cp, mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { basename, join, resolve } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";
import { fileURLToPath } from "node:url";
import { chromium, expect } from "@playwright/test";

const repo = fileURLToPath(new URL("../", import.meta.url));
const examples = join(repo, "spa/example");
const variants = {
  vanilla: "index.html",
  react: "About.jsx",
  vue: "About.vue",
  svelte: "About.svelte",
  solid: "About.jsx",
  preact: "main.jsx",
  lit: "main.js",
  qwik: "src/main.tsx",
  angular: "main.ts",
};
const requested = process.argv.slice(2);
const names = requested.length ? requested : Object.keys(variants);
for (const name of names) assert.ok(Object.hasOwn(variants, name), `Unknown SPA example ${name}`);

const env = { ...process.env, GOWORK: "off", GOFASTR_NO_VERSION_CHECK: "1" };
const modulePath = "github.com/DonaldMurillo/gofastr-plugins";

function start(executable, args, cwd, overrides = {}) {
  const child = spawn(executable, args, { cwd, env: { ...env, ...overrides }, stdio: ["ignore", "pipe", "pipe"] });
  let output = "";
  let finished;
  for (const stream of [child.stdout, child.stderr]) {
    stream.setEncoding("utf8").on("data", (chunk) => { output = (output + chunk).slice(-60_000); });
  }
  const done = new Promise((resolveDone) => {
    child.once("error", (error) => { finished = { error }; resolveDone(finished); });
    child.once("close", (code, signal) => { finished ??= { code, signal }; resolveDone(finished); });
  });
  return { child, done, get finished() { return finished; }, get output() { return output; } };
}

async function stop(process) {
  if (process.finished) return;
  process.child.kill("SIGTERM");
  const timeout = new AbortController();
  try {
    const stopped = await Promise.race([process.done, sleep(12_000, null, { signal: timeout.signal })]);
    if (stopped === null) {
      process.child.kill("SIGKILL");
      await process.done;
      throw new Error("Server did not stop after SIGTERM");
    }
  } finally {
    timeout.abort();
  }
}

async function command(executable, args, cwd, overrides) {
  const process = start(executable, args, cwd, overrides);
  const result = await process.done;
  assert.equal(result.code, 0, `${executable} ${args.join(" ")} failed\n${result.error ?? result.signal ?? ""}\n${process.output}`);
}

async function freePort() {
  const listener = createServer();
  await new Promise((listening, reject) => {
    listener.once("error", reject);
    listener.listen(0, "127.0.0.1", listening);
  });
  const { port } = listener.address();
  await new Promise((closed) => listener.close(closed));
  return port;
}

async function waitForApp(process, origin) {
  const deadline = Date.now() + 120_000;
  while (!process.finished && Date.now() < deadline) {
    const response = await fetch(`${origin}/api/counter`, { signal: AbortSignal.timeout(1000) }).catch(() => null);
    if (response?.ok) return;
    await sleep(150);
  }
  throw new Error(`GoFastr did not start at ${origin}\n${process.output}`);
}

async function checkBackendReload(dev, origin, upstream, appDir) {
  const main = join(appDir, "main.go");
  const source = await readFile(main, "utf8");
  await writeFile(main, source + "\n// Trigger a Go rebuild.\n");
  const deadline = Date.now() + 30_000;
  while (!dev.finished && Date.now() < deadline) {
    const frontend = await fetch(`${upstream}/app/`, { signal: AbortSignal.timeout(1000) });
    assert.equal(frontend.status, 200, "the frontend stayed up while Go rebuilt");
    const backend = await fetch(`${origin}/api/counter`, { signal: AbortSignal.timeout(1000) }).catch(() => null);
    if (backend?.ok && (await backend.json()).count === 0) return;
    await sleep(100);
  }
  throw new Error("GoFastr did not reload after editing main.go");
}

async function checkBrowser(browser, origin, sourceToEdit) {
  const page = await browser.newPage();
  const pageErrors = [];
  page.on("pageerror", (error) => pageErrors.push(error.message));
  page.on("console", (message) => {
    if (message.type() === "error" && !message.text().startsWith("Failed to load resource:")) {
      pageErrors.push(message.text());
    }
  });
  try {
    const socket = sourceToEdit && page.waitForEvent("websocket", {
      predicate: (socket) => socket.url().startsWith(origin.replace(/^http/, "ws") + "/app"),
      timeout: 15_000,
    });
    const [response] = await Promise.all([page.goto(`${origin}/app/about`), socket]);
    assert.equal(response.status(), 200);
    await expect(page.getByRole("heading", { name: "About this demo" })).toBeVisible();
    await expect(page.locator("main")).toHaveCSS("max-width", "612px");

    // The window marker survives client navigation and disappears on reload.
    await page.evaluate(() => { window.spaNavigationCheck = true; });
    await page.getByRole("link", { name: "Counter" }).click();
    await expect(page).toHaveURL((url) => url.origin === origin && ["/app", "/app/"].includes(url.pathname));
    await expect(page.locator("output")).toHaveText("0");
    await page.getByRole("button", { name: "Increment" }).click();
    await expect(page.locator("output")).toHaveText("1");
    assert.deepEqual(await (await page.request.get(`${origin}/api/counter`)).json(), { count: 1 });
    await page.getByRole("link", { name: "About" }).click();
    await expect(page).toHaveURL(`${origin}/app/about`);
    assert.equal(await page.evaluate(() => window.spaNavigationCheck), true);
    await page.goBack();
    await expect(page.getByRole("heading", { name: "GoFastr counter" })).toBeVisible();
    await expect(page.locator("output")).toHaveText("1");
    await page.goForward();
    await expect(page.getByRole("heading", { name: "About this demo" })).toBeVisible();
    const reload = await page.reload();
    assert.equal(reload.status(), 200);
    await expect(page.getByRole("heading", { name: "About this demo" })).toBeVisible();

    if (sourceToEdit) {
      const original = await readFile(sourceToEdit, "utf8");
      try {
        await writeFile(sourceToEdit, original.replace("About this demo", "Updated in development"));
        await expect(page.getByRole("heading", { name: "Updated in development" })).toBeVisible({ timeout: 20_000 });
        assert.deepEqual(await (await page.request.get(`${origin}/api/counter`)).json(), { count: 1 });
      } finally {
        await writeFile(sourceToEdit, original);
      }
    } else {
      assert.equal((await page.request.get(`${origin}/app/assets/missing.js`)).status(), 404);
    }
    assert.deepEqual(pageErrors, []);
  } catch (error) {
    throw new Error(`${error.stack}\n${pageErrors.join("\n")}`);
  } finally {
    await page.close();
  }
}

async function checkExample(browser, workspace, name) {
  const source = name === "vanilla" ? examples : join(examples, name);
  const project = name === "vanilla" ? workspace : join(workspace, name);
  const backend = await freePort();
  const frontend = await freePort();
  const origin = `http://127.0.0.1:${backend}`;
  const upstream = `http://127.0.0.1:${frontend}`;
  await mkdir(project, { recursive: true });
  for (const dir of ["backend", "frontend"]) {
    await cp(join(source, dir), join(project, dir), {
      recursive: true,
      filter: (path) => !["node_modules", "dist", "bin", ".angular"].includes(basename(path)),
    });
  }
  const config = await readFile(join(source, "gofastr.settings.yml"), "utf8");
  await writeFile(join(project, "gofastr.settings.yml"), config.replace(/devURL: "[^"]+"/, `devURL: "${upstream}"`));

  const appDir = join(project, "backend");
  const overrides = { GOFASTR_PLUGIN_CONFIG: join(workspace, "plugins.yml"), GOFASTR_NO_PLUGINS: "" };
  await command("gofastr", ["plugin", "trust", "spa", "--allow-hook", "pre:build", "--allow-override", "dev"], appDir, overrides);
  const dev = start("gofastr", ["dev", "--addr", `127.0.0.1:${backend}`], appDir, overrides);
  try {
    await waitForApp(dev, origin);
    await checkBrowser(browser, origin, join(project, "frontend", variants[name]));
    if (name === "vanilla") await checkBackendReload(dev, origin, upstream, appDir);
  } catch (error) {
    throw new Error(`${error.stack}\n${dev.output}`);
  } finally {
    await stop(dev);
  }
  for (const url of [origin, upstream]) {
    assert.equal(await fetch(url, { signal: AbortSignal.timeout(1000) }).catch(() => null), null, `${url} stayed open`);
  }

  await command("gofastr", ["build"], appDir, overrides);
  const binary = resolve(appDir, "bin", process.platform === "win32" ? "server.exe" : "server");
  const production = start(binary, [], appDir, { PORT: `127.0.0.1:${backend}`, GOFASTR_DEV: "0" });
  try {
    await waitForApp(production, origin);
    await checkBrowser(browser, origin);
  } catch (error) {
    throw new Error(`${error.stack}\n${production.output}`);
  } finally {
    await stop(production);
  }
}

const workspace = await mkdtemp(join(tmpdir(), "gofastr-spa-examples-"));
try {
  await command("go", ["mod", "init", `${modulePath}/spa/example/verification`], workspace);
  await command("go", ["mod", "edit", `-require=${modulePath}@v0.0.0`, `-replace=${modulePath}=${repo}`], workspace);
  await cp(join(repo, "go.sum"), join(workspace, "go.sum"));
  // Seed the temporary module graph before the first GoFastr build.
  await writeFile(join(workspace, "tools.go"), `package verification\nimport _ "${modulePath}/spa"\n`);
  await command("go", ["mod", "tidy"], workspace);
  await cp(join(examples, "vite-shared.mjs"), join(workspace, "vite-shared.mjs"));
  await mkdir(join(workspace, "internal/demo"), { recursive: true });
  await cp(join(examples, "internal/demo/style.css"), join(workspace, "internal/demo/style.css"));
  const browser = await chromium.launch({ executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH });
  try {
    for (const name of names) {
      try {
        await checkExample(browser, workspace, name);
        console.log(`${name} passed development and production checks`);
      } catch (error) {
        console.error(`${name} failed\n${error.stack}`);
        process.exitCode = 1;
      }
    }
  } finally {
    await browser.close();
  }
} finally {
  await rm(workspace, { recursive: true, force: true });
}
