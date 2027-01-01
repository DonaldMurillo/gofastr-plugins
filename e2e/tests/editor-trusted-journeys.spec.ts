// User-journey e2e tests for the trusted in-page Rich Text editor mount.
import { test, expect, type Page } from "@playwright/test";
import { EMPTY_DOC, TRUSTED_SURFACE, registerEditorJourneys } from "./editor-journeys.shared";

registerEditorJourneys(TRUSTED_SURFACE);

// ---------------------------------------------------------------------------
// Trusted-mount-only journeys (the opt-out's specific promises)

test.describe("trusted in-page mount (mode-specific)", () => {
  const TRUSTED = "/__gofastr/plugin/richtext/trusted";
  const editor = (page: Page) => page.locator(".ProseMirror");

  test.beforeEach(async ({ page, request, baseURL }) => {
    await request.post(`${baseURL}/__gofastr/plugin/richtext/save`, { data: EMPTY_DOC });
    await page.goto(TRUSTED);
    await page.waitForFunction(
      () => (window as unknown as { __richtextTrustedReady?: boolean }).__richtextTrustedReady === true
    );
  });

  test("mounts frameless: no iframe anywhere, editor lives in the page DOM", async ({ page }) => {
    await expect(page.locator("iframe")).toHaveCount(0);
    await expect(editor(page)).toBeVisible();
    // The overlays live inside the scoped wrapper, not on document.body.
    const scoped = await page
      .locator(".gofastr-richtext-trusted .richtext-slash-menu")
      .count();
    expect(scoped).toBe(1);
  });

  test("save round-trips: Mod+S persists, reload restores the doc", async ({ page }) => {
    await editor(page).click();
    await page.keyboard.type("persist me across reloads");
    await page.keyboard.press("ControlOrMeta+s");
    await page.waitForTimeout(500); // save POST is fire-and-forget

    await page.reload();
    await page.waitForFunction(
      () => (window as unknown as { __richtextTrustedReady?: boolean }).__richtextTrustedReady === true
    );
    await expect(editor(page)).toContainText("persist me across reloads");
  });

  test("overlays stay anchored while the page scrolls", async ({ page }) => {
    // The page (not a frame viewport) scrolls in trusted mode, so a fixed-
    // position overlay must follow its anchor. The slash menu re-places
    // against the caret on scroll; the drag handle hides (it re-anchors on
    // the next mouse move — a stale handle must never float mid-page).
    await editor(page).click();
    for (let i = 0; i < 14; i++) {
      await page.keyboard.type(`line ${i}`);
      await page.keyboard.press("Enter");
    }

    // Drag handle: visible on hover, hidden once the page scrolls.
    //
    // The hover is retried against FRESH geometry each attempt. Typing 14
    // lines autoscrolls the page, and a box read while that scroll is still
    // settling points at where the paragraph was, not where the pointer will
    // land — so the mouse arrives over nothing and the handle stays hidden.
    // That is the flake in #53: it never reproduced in isolation, only in the
    // full suite, because only there is the scroll still moving. Re-reading
    // the box per attempt tests the plugin instead of the runner's timing.
    const firstP = editor(page).locator("p").first();
    const handle = page.locator(".richtext-draghandle");
    await expect(async () => {
      const fb = (await firstP.boundingBox())!;
      await page.mouse.move(fb.x + 40, fb.y + fb.height / 2);
      await expect(handle).toBeVisible({ timeout: 1_000 });
    }).toPass({ timeout: 10_000 });
    await page.mouse.wheel(0, 120);
    await expect(handle).toBeHidden();

    // Slash menu: opens at the caret and FOLLOWS it when the page scrolls.
    await page.keyboard.type("/");
    const menu = page.locator(".richtext-slash-menu");
    await expect(menu).toBeVisible();
    // Guarantee there is room to scroll UP, then scroll a known distance.
    //
    // `mouse.wheel` is a request, not a movement. Near the top of the document
    // the browser clamps it, and sometimes it lands before the page is
    // scrollable and does nothing at all. Both were happening here: CI saw
    // drifts of 26 and 18 px, which are exactly 74 px and 82 px of realized
    // scroll — a menu that DID follow, measured against a 100 px scroll that
    // never happened — and chromium locally saw a realized scroll of 0.
    //
    // The menu re-anchors on the `scroll` event (`ui.ts`: window scroll
    // listener, capture + passive), so scrolling programmatically drives the
    // exact same code path with none of the ambiguity.
    await page.evaluate(() => {
      if (window.scrollY < 150) window.scrollTo(0, 150);
    });
    await expect.poll(async () => page.evaluate(() => window.scrollY)).toBeGreaterThanOrEqual(150);

    const before = (await menu.boundingBox())!;
    const scrollBefore = await page.evaluate(() => window.scrollY);
    await page.evaluate(() => window.scrollBy(0, -100));

    // Still measured against the scroll the page ACTUALLY performed. A menu
    // that does not follow drifts by the whole realized scroll, so the 8 px
    // tolerance catches the failure this test exists for.
    let realized = 0;
    await expect
      .poll(
        async () => {
          realized = scrollBefore - (await page.evaluate(() => window.scrollY));
          const after = (await menu.boundingBox())!;
          return Math.abs(after.y - (before.y + realized));
        },
        { timeout: 5_000, message: "menu never re-anchored to its caret after the page scrolled" }
      )
      .toBeLessThanOrEqual(8);

    // Without this the test passes vacuously when the page did not scroll:
    // realized = 0 turns the assertion above into "the menu did not move",
    // which is trivially true of a menu broken in exactly this way.
    expect(realized, "the page never scrolled, so nothing was proven").toBeGreaterThan(40);
  });

  test("theme tokens inherit natively: toggling the page theme restyles the editor with no plugin traffic", async ({ page }) => {
    // The background lives on the scoped wrapper (the rescoped body rule);
    // .ProseMirror itself is transparent.
    const bgOf = () =>
      page
        .locator(".gofastr-richtext-trusted")
        .evaluate((el: HTMLElement) => getComputedStyle(el).backgroundColor);
    await editor(page).click();
    await page.keyboard.type("theme me");
    const before = await bgOf();
    await page.locator("#demo-scheme-toggle").click();
    await expect
      .poll(bgOf, { message: "editor background should follow the page theme instantly" })
      .not.toBe(before);
  });
});
