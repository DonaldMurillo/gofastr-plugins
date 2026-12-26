// User-journey e2e tests for the sandboxed iframe Rich Text editor mount.
import { test, expect, type Page } from "@playwright/test";
import { EMPTY_DOC, SANDBOXED_SURFACE, registerEditorJourneys } from "./editor-journeys.shared";

registerEditorJourneys(SANDBOXED_SURFACE);

// ---------------------------------------------------------------------------
// Sandboxed-mount-only journeys (iframe geometry)

test.describe("sandboxed iframe (frame-specific)", () => {
  const frame = (page: Page) => page.frameLocator("iframe");
  const editor = (page: Page) => frame(page).locator(".ProseMirror");

  test.beforeEach(async ({ page, request, baseURL }) => {
    await request.post(`${baseURL}/__gofastr/plugin/richtext/save`, { data: EMPTY_DOC });
    await page.goto("/richtext");
    await page.waitForFunction(() => {
      const f = document.querySelector("iframe") as (HTMLIFrameElement & { __richtextReady?: boolean }) | null;
      return !!f && f.__richtextReady === true;
    });
  });

  test("dismissing the menu by clicking the host page shrinks the frame back", async ({ page }) => {
    // The exact user report: open "/", then interact elsewhere — the menu must
    // close (frame blur produces no editor transaction, so this needs its own
    // listener) and the frame must return to its pre-menu height instead of
    // leaving the page permanently pushed down.
    await editor(page).click();
    await page.keyboard.type("hello");
    const h0 = (await page.locator("iframe").boundingBox())!.height;

    await page.keyboard.press("Enter");
    await page.keyboard.type("/");
    const menu = frame(page).locator(".richtext-slash-menu");
    await expect(menu).toBeVisible();
    await expect
      .poll(async () => (await page.locator("iframe").boundingBox())!.height, {
        message: "frame should grow to fit the open menu",
      })
      .toBeGreaterThan(h0 + 50);

    await page.locator("header h1").click();
    await expect(menu).toBeHidden();
    await expect
      .poll(async () => (await page.locator("iframe").boundingBox())!.height, {
        message: `frame should shrink back to ~${h0}px after dismissal`,
      })
      .toBeLessThanOrEqual(h0 + 40); // one extra empty line remains
  });

  test("slash menu is never clipped by the iframe edge (short doc, caret at bottom)", async ({ page }) => {
    // Replicates the user-reported bug: a few blocks, then "/" on the last
    // line of a short doc — the menu opened below the caret and was CUT OFF at
    // the iframe boundary, because the frame is autosized to content only.
    await editor(page).click();
    await page.keyboard.type("# sdfsd");
    await page.keyboard.press("Enter");
    await page.keyboard.type("dmfnwkre");
    await page.keyboard.press("Enter");

    // Height AFTER the content but BEFORE the menu — the shrink-back baseline
    // (the frame is content-hugging, so the baseline must include the doc).
    await page.waitForTimeout(400); // let the resize RPC settle
    const h0 = (await page.locator("iframe").boundingBox())!.height;
    await page.keyboard.type("/");

    const menu = frame(page).locator(".richtext-slash-menu");
    await expect(menu).toBeVisible();
    await page.waitForTimeout(400); // let the overlay-aware resize RPC round-trip

    const menuBox = (await menu.boundingBox())!;
    const frameBox = (await page.locator("iframe").boundingBox())!;
    const grownHeight = frameBox.height;
    expect(
      menuBox.y + menuBox.height,
      `menu bottom ${menuBox.y + menuBox.height} pokes past iframe bottom ${frameBox.y + frameBox.height} — clipped`
    ).toBeLessThanOrEqual(frameBox.y + frameBox.height + 2);
    // The menu genuinely grew the frame (the whole point of the fix).
    expect(grownHeight).toBeGreaterThan(h0 + 100);

    // Close the menu: the frame must shrink back toward the content height — NOT
    // stay menu-sized (the ratchet bug kept it grown forever). Assert it drops
    // well below the grown height (a persisting "/" line + the toolbar add a
    // little, so allow generous slack over the exact pre-menu baseline).
    await page.keyboard.press("Escape");
    await expect
      .poll(async () => (await page.locator("iframe").boundingBox())!.height, {
        message: `frame should shrink back from the grown ${grownHeight}px toward ~${h0}px`,
      })
      .toBeLessThan(h0 + 80);

    // The proof of usability: reopen and click an item deep in the menu.
    await page.keyboard.press("Backspace"); // remove the "/" Escape left behind
    await page.keyboard.type("/");
    await expect(menu).toBeVisible();
    // The grown frame can extend below the page fold (the demo page has a
    // hero above the editor) and Chromium does not auto-scroll the OUTER page
    // for an element inside the frame — bring the frame's bottom on-screen.
    await page.evaluate(() => window.scrollTo(0, document.body.scrollHeight));
    await frame(page).locator(".richtext-slash-item", { hasText: "Table" }).click();
    await expect(editor(page).locator("table")).toHaveCount(1);
  });
});
