// User-journey e2e for the mermaid plugin — the second heavy-JS plugin, which
// the review flagged as having NO Playwright coverage (only a chromedp mount
// canary). This specifically pins the autosave path that was shipped dead:
// editing the diagram source must persist and survive a reload.
import { test, expect } from "@playwright/test";

const MERMAID = "/mermaid";
const SAVE = "/__gofastr/plugin/mermaid/save";

// The frame's textarea lives inside the sandboxed iframe.
function source(page: import("@playwright/test").Page) {
  return page.frameLocator("iframe").locator("#mermaid-source");
}

async function ready(page: import("@playwright/test").Page) {
  await page.waitForFunction(
    () => {
      const f = document.querySelector("iframe") as (HTMLIFrameElement & { __mermaidReady?: boolean }) | null;
      return !!f && f.__mermaidReady === true;
    },
    undefined,
    { timeout: 15_000 }
  );
}

test.beforeEach(async ({ page, request, baseURL }) => {
  // Reset the shared demo diagram to a known baseline.
  await request.post(`${baseURL}${SAVE}`, {
    data: { docId: "demo", source: "graph TD; A-->B", schemaVersion: "mermaid-v1" },
  });
  await page.goto(MERMAID);
  await ready(page);
});

test("invalid syntax reports a parse error instead of leaving the last good diagram up", async ({ page }) => {
  const frame = page.frameLocator("iframe");
  const editor = frame.locator("textarea").first();
  await expect(frame.locator("svg")).toHaveCount(1, { timeout: 25_000 });

  await editor.click();
  await editor.fill("graph TD\n  A --> ((((( unclosed");

  // Two properties, and the second is the one that matters. Reporting the
  // error is good; leaving the PREVIOUS diagram on screen while reporting it
  // would be worse than either, because the picture would no longer describe
  // the source and nothing would say which one to believe.
  await expect(frame.locator("body")).toContainText(/parse error/i, { timeout: 15_000 });
  await expect(frame.locator("svg"), "a stale diagram must not outlive its source").toHaveCount(0);
});

test("mounts sandboxed with no console errors and renders a diagram", async ({ page }) => {
  const errors: string[] = [];
  page.on("console", (m) => m.type() === "error" && errors.push(m.text()));
  page.on("pageerror", (e) => errors.push(String(e)));

  // The preview must contain an SVG rendered from the source.
  await expect(page.frameLocator("iframe").locator("svg")).toBeVisible({ timeout: 10_000 });
  expect(errors.filter((e) => !/favicon/i.test(e))).toEqual([]);
});

test("editing the source autosaves and survives a reload (the previously-dead save path)", async ({ page }) => {
  const ta = source(page);
  await ta.click();
  const saved = page.waitForResponse(
    (r) => r.url().includes(SAVE) && r.request().method() === "POST" && r.ok(),
    { timeout: 10_000 },
  );
  await ta.fill("sequenceDiagram; Alice->>Bob: Hello");

  // Autosave debounce is 2s; wait for the actual POST /save response, then reload.
  await saved;
  await page.reload();
  await ready(page);
  await expect(source(page)).toHaveValue(/Alice->>Bob: Hello/);
});

test("defaults to classic look and dagre layout, while front matter and init directives still win", async ({
  page,
}) => {
  const frame = page.frameLocator("iframe");
  const ta = source(page);
  const flowchart = "graph LR\n  A[Start] --> B[End]\n  A --> C[Other]";

  // 1. Plain diagram with no directives must keep the v11 defaults:
  //    classic look (data-look="classic") and dagre curved edges (cubic C).
  await ta.click();
  await ta.fill(flowchart);
  const firstNode = frame.locator("svg g.node").first();
  const firstEdge = frame.locator("svg path.flowchart-link").first();
  await expect(firstNode).toHaveAttribute("data-look", "classic", { timeout: 15_000 });
  await expect
    .poll(async () => (await firstEdge.getAttribute("d")) ?? "", { timeout: 15_000 })
    .toMatch(/[Cc]/);

  // 2. YAML front matter overrides both look and layout (ELK draws orthogonal L/Q paths).
  await ta.fill(`---\nconfig:\n  look: neo\n  layout: elk\n---\n${flowchart}`);
  await expect(firstNode).toHaveAttribute("data-look", "neo", { timeout: 15_000 });
  await expect
    .poll(async () => (await firstEdge.getAttribute("d")) ?? "", { timeout: 15_000 })
    .toMatch(/Q/);
  expect((await firstEdge.getAttribute("d")) ?? "").not.toMatch(/[Cc]/);

  // 3. %%{init: ...}%% directive also overrides both defaults.
  await ta.fill(`%%{init: {"look": "neo", "layout": "elk"}}%%\n${flowchart}`);
  await expect(firstNode).toHaveAttribute("data-look", "neo", { timeout: 15_000 });
  await expect
    .poll(async () => (await firstEdge.getAttribute("d")) ?? "", { timeout: 15_000 })
    .toMatch(/Q/);
  expect((await firstEdge.getAttribute("d")) ?? "").not.toMatch(/[Cc]/);
});
