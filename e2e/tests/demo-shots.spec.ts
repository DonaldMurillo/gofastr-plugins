// Every demo page, both themes, captured for human review.
//
// docs/demo-page-design.md opens with "look at all four. Not the DOM, the
// pixels", and every visual defect this repo has shipped was found that way and
// by nothing else: a pdf mount rendered inside its own fact-chip row, a scanner
// whose phone viewport showed toolbars and not one line of document, a result
// line duplicated between frame and page. Every one of those passed the whole
// test suite.
//
// So this captures the pixels on every run and hands them to CI as an artifact.
// It cannot judge them — nothing here asserts a design — but it removes the
// excuse that looking was inconvenient.
//
// Opt-in like the editor shots: SHOTS=1 npm run shots. Output is gitignored.
import { test, expect, type Page } from "@playwright/test";
import { PAGES, RECIPES } from "./pages";
import { mkdirSync } from "node:fs";

const SHOTS = process.env.SHOTS === "1";
const DIR = "shots";
const RECIPE_SET = new Set(RECIPES);

const RAW_SHOT_SLUGS = (process.env.SHOT_SLUGS || "").trim();
const TARGET_PAGES: string[] = RAW_SHOT_SLUGS
  ? [...new Set(RAW_SHOT_SLUGS.split(/[\s,]+/).map((s) => s.trim()).filter(Boolean))].filter((s) =>
      PAGES.includes(s),
    )
  : PAGES;

test.skip(!SHOTS, "screenshot capture is opt-in: SHOTS=1 npm run shots");
test.describe.configure({ mode: "parallel" });

test.beforeAll(() => mkdirSync(DIR, { recursive: true }));

/**
 * One test per page, from plugins.json plus the two recipes.
 *
 * Generated statically rather than discovered inside one big test, because a
 * single test capturing seventeen pages is a single timeout and a single
 * retry: on CI the batch blew a five-minute budget and Playwright then redid
 * all seventeen. Per page, a failure names the page and the retry costs one
 * page.
 *
 * plugins.json is the source of truth for what ships, and Go's
 * TestGalleryListsEveryShippedPlugin already ties the gallery to it, so a
 * plugin cannot ship uncaptured. The coverage test below closes the other
 * direction: a page in the gallery that is not in this list fails.
 */
// Derived from plugins.json + recipes/ — see tests/pages.ts for why neither
// list is written out here any more.

function routeFor(slug: string): string {
  return RECIPE_SET.has(slug) ? `/recipes/${slug}` : `/${slug}`;
}

async function twoFrames(page: Page): Promise<void> {
  await page.evaluate(
    () =>
      new Promise<void>((resolve) =>
        requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
      ),
  );
}

/**
 * Wait for the plugin to be up, generically.
 *
 * The broker sets __pluginReady on every sandboxed frame it mounts, so this
 * needs no per-plugin knowledge and cannot fall behind a new plugin's private
 * readiness mirror. Trusted host-page plugins and recipe landing pages have no
 * sandboxed frame at all, so they settle immediately once loaded — this is a
 * capture, and a blank shot of a broken page is itself the finding.
 */
async function settle(page: Page): Promise<void> {
  await page
    .waitForFunction(
      () => {
        const f = document.querySelector("iframe[sandbox]") as
          | (HTMLIFrameElement & { __pluginReady?: boolean; __pluginTheme?: { scheme?: string } })
          | null;
        if (!f) return true;
        return f.__pluginReady === true;
      },
      undefined,
      { timeout: 20_000 }
    )
    .catch(() => {
      /* captured as-is; see above */
    });
  await twoFrames(page);
}

async function waitForSchemeBridge(page: Page, scheme: "light" | "dark"): Promise<void> {
  await page
    .waitForFunction(
      (want) => document.documentElement.dataset.colorScheme === want,
      scheme,
      { timeout: 3_000 }
    )
    .catch(() => {
      /* best effort */
    });
  if (await page.locator("iframe[sandbox]").count()) {
    await expect(page.frameLocator("iframe[sandbox]").first().locator("html"))
      .toHaveAttribute("data-color-scheme", scheme, { timeout: 3_000 })
      .catch(() => {
        /* best effort: some frames may not mirror data-color-scheme */
      });
  }
  await twoFrames(page);
}

async function applyScheme(page: Page, scheme: "light" | "dark"): Promise<void> {
  const current = await page.evaluate(() => document.documentElement.dataset.colorScheme);
  if (current === scheme) return;
  // Best effort, on purpose. The tour plugin lays a spotlight overlay across
  // the page, so its toggle is not clickable while the tour runs — and a
  // capture job that fails because one page's control is obstructed captures
  // nothing, which is worse than capturing that page in one scheme. Fall
  // back to setting the attribute directly; if even that does not take, the
  // shot is still taken and the reader sees what is there.
  const toggle = page.locator("#demo-scheme-toggle");
  if (await toggle.count()) {
    await toggle
      .first()
      .click({ timeout: 1_500 })
      .catch(async () => {
        await page.evaluate((s) => {
          document.documentElement.dataset.colorScheme = s;
        }, scheme);
      });
    await waitForSchemeBridge(page, scheme);
  } else {
    await page.evaluate((s) => {
      document.documentElement.dataset.colorScheme = s;
      if (document.documentElement.hasAttribute("data-theme")) {
        document.documentElement.setAttribute("data-theme", s);
      }
    }, scheme);
    await twoFrames(page);
  }
}

for (const slug of TARGET_PAGES) {
  test(`shots: ${slug}`, async ({ page }) => {
    test.setTimeout(120_000);
    const route = routeFor(slug);
    await page.setViewportSize({ width: 1280, height: 900 });
    await page.goto(route);
    await applyScheme(page, "light");
    await settle(page);
    await page.screenshot({ path: `${DIR}/demo-${slug}-light.png`, fullPage: true });

    await applyScheme(page, "dark");
    await page.screenshot({ path: `${DIR}/demo-${slug}-dark.png`, fullPage: true });

    // 390px, where the real defects have been: a frame height that fits a
    // toolbar and no content, controls that wrap into a column, cards that
    // stop stacking. The design standard names this width specifically.
    // Resize in-place (avoids a full second page reload & bundle boot) and
    // give responsive layouts / sandboxed resize observers two frames to settle.
    await page.setViewportSize({ width: 390, height: 844 });
    await twoFrames(page);
    await page.screenshot({ path: `${DIR}/demo-${slug}-mobile.png`, fullPage: true });
  });
}

// The other direction: a page reachable from the gallery that nothing above
// captures. plugins.json covers the plugins; this catches anything else the
// gallery grows.
test("every gallery entry is captured", async ({ page }) => {
  await page.goto("/");
  const slugs = await page.locator(".nav-item").evaluateAll((els) =>
    els.map((e) => (e as HTMLElement).dataset.slug ?? "").filter(Boolean)
  );
  expect(slugs.length, "the gallery listed no plugins at all").toBeGreaterThan(5);
  const missing = slugs.filter((s) => !PAGES.includes(s));
  expect(missing, `the gallery links pages that no shot covers: ${missing.join(", ")}`).toEqual([]);
});
