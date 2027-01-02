// User-journey e2e for the PDF viewer / editor / redactor plugin — the fourth
// sandboxed heavy-JS plugin.
//
// This file pins the properties that are load-bearing for a REDACTOR and that a
// unit test cannot see, in both engines:
//
//   1. the frame is genuinely OPAQUE. Everything else in this plugin's security
//      story is downstream of that, so it is asserted directly (cookies,
//      window.parent and storage all unreachable) rather than inferred from the
//      sandbox attribute.
//   2. pdf.js boots WORKER-FREE and fetches nothing. Under the framed CSP a real
//      Worker is impossible (worker-src falls back to default-src, no blob:) and
//      connect-src is 'none', so the document bytes must arrive over the bridge.
//   3. a page actually renders PIXELS. "No error" is not the same as "rendered"
//      here: the JPX/JBIG2 wasm trap produced a perfectly silent BLANK page, and
//      a blank page is the one failure a redaction user would never notice.
//
// Feature journeys (annotate, forms, page ops, redact + export) live alongside
// these as those modes land; they build on the same mirrors.
import { test, expect, type Page } from "@playwright/test";

const PDF = "/pdf";

type PdfFrame = HTMLIFrameElement & {
  __pdfRendered?: boolean;
  __pdfError?: string;
  __pdfText?: string;
  __pdfPageCount?: number;
  __pdfNonBlank?: boolean;
  __pdfNonWhitePixels?: number;
  __pdfPdfjsVersion?: string;
  __pdfProbes?: { cookieEmpty: boolean; parentBlocked: boolean; storageBlocked: boolean };
};

const mirror = <K extends keyof PdfFrame>(page: Page, key: K) =>
  page.evaluate((k) => {
    const f = document.querySelector("iframe") as PdfFrame | null;
    return f ? f[k as keyof PdfFrame] : undefined;
  }, key as string);

async function ready(page: Page) {
  await page.waitForFunction(
    () => {
      const f = document.querySelector("iframe") as PdfFrame | null;
      if (!f) return false;
      if (f.__pdfError) throw new Error("frame reported render error: " + f.__pdfError);
      return f.__pdfRendered === true;
    },
    undefined,
    { timeout: 25_000 }
  );
}

test.beforeEach(async ({ page }) => {
  await page.goto(PDF);
  await ready(page);
  // Scroll the mount into view before any journey touches it. The demo page
  // has a hero above the frame, so on a 720px viewport the frame's lower half
  // starts below the fold — and Playwright cannot bring an element that lives
  // INSIDE the iframe into view by scrolling, because scrolling the frame's
  // own document does not move the frame on the host page. Clicks on the
  // redaction confirm and the occurrences button failed with "element is
  // outside of the viewport" for exactly that reason. A user scrolls; so does
  // the journey.
  await page.locator(".editor-card").scrollIntoViewIfNeeded();
});

test("mounts in a genuinely opaque sandbox with no console/boot errors", async ({ page }) => {
  const errors: string[] = [];
  page.on("console", (m) => m.type() === "error" && errors.push(m.text()));
  page.on("pageerror", (e) => errors.push(String(e)));

  await page.reload();
  await ready(page);

  // The opacity assertion. A sandbox attribute can be edited; these three
  // probes are the observable consequence of allow-same-origin being absent,
  // and they are what actually guarantees a confidential document cannot reach
  // host cookies, storage or the host DOM.
  const probes = await mirror(page, "__pdfProbes");
  expect(probes, "frame must expose isolation probes").toBeTruthy();
  expect(probes).toEqual({ cookieEmpty: true, parentBlocked: true, storageBlocked: true });

  expect(errors.filter((e) => !/favicon/i.test(e))).toEqual([]);
});

test("a document the host cannot fetch is reported, not left as a blank page", async ({ page }) => {
  // The frame cannot fetch its own document: connect-src 'none' means the host
  // relays the bytes. Break only that relay and leave everything else alone.
  await page.route("**/doc/**", (r) => r.abort());
  await page.goto("/pdf");

  // The adapter has always sent renderError on this path, and its comment has
  // always claimed the frame turns it into a visible error. The frame had no
  // handler, so the router dropped it: a full toolbar over an empty page,
  // silent except for a console line. That reads as a broken plugin rather
  // than a document that could not be loaded.
  const body = page.frameLocator("iframe").locator("body");
  await expect(body).toContainText(/failed|error|could not/i, { timeout: 20_000 });
});

test("renders real pixels, not just an error-free blank page", async ({ page }) => {
  expect(await mirror(page, "__pdfNonBlank")).toBe(true);

  // A floor, not an exact count: engines antialias differently and the sample
  // is deliberately simple. Zero is the failure this guards — a silently blank
  // canvas is exactly what the JPEG2000/JBIG2 wasm trap produced.
  const px = (await mirror(page, "__pdfNonWhitePixels")) as number;
  expect(px).toBeGreaterThan(1000);
});

test("exposes a text layer for selection, copy and screen readers", async ({ page }) => {
  const text = (await mirror(page, "__pdfText")) as string;
  expect(text).toContain("SPIKE_SECRET_ALPHA");

  const pages = (await mirror(page, "__pdfPageCount")) as number;
  expect(pages).toBeGreaterThanOrEqual(1);
});

test("the frame issues no programmatic network requests of its own", async ({ page }) => {
  // connect-src 'none' plus an opaque origin means the frame cannot fetch —
  // not its fonts, not its cMaps, and above all not the document. If this ever
  // regresses, the plugin has quietly acquired an exfiltration channel.
  //
  // The document IS fetched — /__gofastr/plugin/pdf/doc/{id} — but by the HOST
  // page adapter, which is privileged, same-origin, and carries the session and
  // CSRF token. That is the design, so the URL alone cannot distinguish a
  // legitimate host fetch from a frame escape. The originating frame can, so
  // that is what this asserts: no xhr/fetch may originate anywhere but the main
  // frame. (The frame's own <script>/<link> sub-resources are loaded by the
  // browser, not by frame code, and are a different resourceType.)
  const offenders: string[] = [];
  page.on("request", (r) => {
    const type = r.resourceType();
    if (type !== "xhr" && type !== "fetch") return;
    const f = r.frame();
    if (f && f !== page.mainFrame()) offenders.push(`${type} ${new URL(r.url()).pathname}`);
  });

  await page.reload();
  await ready(page);

  expect(offenders, `frame made programmatic requests: ${offenders.join(", ")}`).toEqual([]);
});

// --- redaction ------------------------------------------------------------
//
// The journey the whole plugin exists for. It asserts against the bytes the
// HOST actually stored, not against the frame's opinion of its own work: a
// verifier grading its own homework proves nothing, and "the UI said done" is
// exactly the failure mode a redaction tool must not have.

const SECRET = "SPIKE_SECRET_ALPHA";
// A rect over the secret line, in PDF user space (points, bottom-left origin).
const SECRET_RECT = [40, 700, 400, 40];

test("redaction removes the content from the exported file, and proves it", async ({ page, request }) => {
  const frame = page.frameLocator("iframe");
  const inner = page.frames().find((f) => f !== page.mainFrame());
  expect(inner, "pdf frame must be present").toBeTruthy();

  // Author the redaction through the frame's own hook, then drive the real
  // arm/confirm UI — the confirmation is a load-bearing part of the design, so
  // the test goes through it rather than around it.
  await inner!.evaluate(
    ([pg, rect, reason]) =>
      (window as unknown as { __pdfAddRedaction: (p: number, r: number[], s: string) => void })
        .__pdfAddRedaction(pg as number, rect as number[], reason as string),
    [1, SECRET_RECT, "PII"]
  );
  await expect(frame.locator('button[aria-label="Apply redaction"]')).toBeVisible();
  await frame.locator('button[aria-label="Apply redaction"]').click();
  await frame.locator(".pdf-redact-confirm-btn").click();

  // Wait for the pipeline to settle via the HOST-side mirror.
  await page.waitForFunction(
    () => {
      const f = document.querySelector("iframe") as (HTMLIFrameElement & { __pdfRedactState?: string }) | null;
      return f?.__pdfRedactState === "done" || f?.__pdfRedactState === "error";
    },
    undefined,
    { timeout: 60_000 }
  );

  const result = await page.evaluate(() => {
    const f = document.querySelector("iframe") as HTMLIFrameElement & {
      __pdfRedactState?: string;
      __pdfLastVerifyReport?: { ok: boolean; checks: { name: string; ok: boolean }[] };
      __pdfLastExportUrl?: string;
      __pdfLastExportError?: string;
    };
    return {
      state: f.__pdfRedactState,
      report: f.__pdfLastVerifyReport,
      url: f.__pdfLastExportUrl,
      error: f.__pdfLastExportError,
    };
  });

  expect(result.error ?? null, "export must not error").toBeNull();
  expect(result.state).toBe("done");

  // All six checks must pass. Naming them makes a silently-dropped check visible
  // — an empty checks array would otherwise satisfy an `every()`.
  expect(result.report?.ok).toBe(true);
  expect(result.report?.checks.map((c) => c.name).sort()).toEqual(
    ["annotations", "byteSearch", "incremental", "metadata", "rectIntersect", "textExtract"]
  );
  for (const c of result.report!.checks) expect(c.ok, `check ${c.name} must pass`).toBe(true);

  // Now the independent part: fetch what the host actually stored and search it
  // ourselves.
  expect(result.url, "host must return an export URL").toBeTruthy();
  const stored = await request.get(result.url!);
  expect(stored.ok()).toBe(true);
  const body = await stored.body();
  expect(body.length).toBeGreaterThan(1000);

  // SELF-CHECK FIRST. A plain `body.includes("SPIKE_SECRET_ALPHA")` would be
  // VACUOUS here: pdf-lib writes text as hex strings inside FlateDecode
  // streams, so the literal never appears in the raw bytes even BEFORE
  // redaction — the assertion would pass against an untouched file and prove
  // nothing. So we run the same search against the original document and
  // require it to FIND the secret. If this self-check ever stops finding it,
  // the search is broken and the absence check below is worthless.
  const original = await request.get("/__gofastr/plugin/pdf/doc/demo");
  expect(original.ok()).toBe(true);
  expect(
    await containsDecoded(await original.body(), SECRET),
    "self-check: the search must FIND the secret in the un-redacted source, " +
      "otherwise the absence assertion below is vacuous"
  ).toBe(true);

  expect(
    await containsDecoded(body, SECRET),
    "secret must not survive anywhere in the exported bytes"
  ).toBe(false);
});

// The occurrences assist is the answer to the likeliest real redaction mistake:
// redacting one instance of a string and missing three. Its button shipped
// closing the modal without resolving the arm/confirm promise, which left
// `redactBusy` true forever — so every later "Apply redaction" hit the
// re-entrancy guard and returned silently. The user took the assist's advice
// and lost the ability to redact for the rest of the session, with no error
// anywhere. Nothing caught it because no line in the sample document repeated,
// so the button never rendered; page 2 now repeats page 1's title to make this
// path reachable at all.
//
// The assertion is deliberately "the flow still works afterwards", not "the
// button called a callback": what broke was the ability to finish the job.
const REPEATED_LINE = "GoFastr PDF viewer — opaque-origin sandboxed iframe spike";
// A rect over page 1's title line, in PDF user space (A4 = 595x842, y up).
const TITLE_RECT = [50, 770, 460, 26];

test("the occurrences assist adds rects and leaves redaction still usable", async ({ page }) => {
  // Two rasterization passes over two pages at 200 DPI, on the main thread.
  // The default 30s budget is not enough headroom for that on a loaded runner,
  // and a wait longer than the test timeout can never actually be honoured.
  test.slow();
  const frame = page.frameLocator("iframe");
  const inner = page.frames().find((f) => f !== page.mainFrame());
  expect(inner, "pdf frame must be present").toBeTruthy();

  await inner!.evaluate(
    ([pg, rect, reason]) =>
      (window as unknown as { __pdfAddRedaction: (p: number, r: number[], s: string) => void })
        .__pdfAddRedaction(pg as number, rect as number[], reason as string),
    [1, TITLE_RECT, "title"]
  );
  await frame.locator('button[aria-label="Apply redaction"]').click();

  // The assist only renders when the needle genuinely occurs elsewhere. If this
  // button is missing the sample document stopped repeating that line, and the
  // rest of the test would silently assert nothing.
  const addAll = frame.locator("button.pdf-redact-add-occ");
  await expect(
    addAll,
    `the occurrences assist must appear — page 2 must still repeat "${REPEATED_LINE}"`
  ).toBeVisible();
  await addAll.click();

  // The modal closes and the rects are added; the flow must be back at rest.
  await expect(frame.locator(".pdf-redact-confirm-btn")).toHaveCount(0);
  await expect(
    frame.locator('button[aria-label="Apply redaction"]'),
    "Apply must still be offered after taking the assist"
  ).toBeVisible();

  // The real proof: apply again and require the pipeline to actually finish.
  // Before the fix this click was swallowed by the redactBusy guard and the
  // state below never left "armed".
  await frame.locator('button[aria-label="Apply redaction"]').click();
  await frame.locator(".pdf-redact-confirm-btn").click();
  await page.waitForFunction(
    () => {
      const f = document.querySelector("iframe") as (HTMLIFrameElement & { __pdfRedactState?: string }) | null;
      return f?.__pdfRedactState === "done" || f?.__pdfRedactState === "error";
    },
    undefined,
    { timeout: 60_000 }
  );

  const state = await page.evaluate(() => {
    const f = document.querySelector("iframe") as HTMLIFrameElement & {
      __pdfRedactState?: string;
      __pdfLastExportError?: string;
    };
    return { state: f.__pdfRedactState, error: f.__pdfLastExportError };
  });
  expect(state.error ?? null, "redaction must not error").toBeNull();
  expect(state.state, "redaction must complete after using the assist").toBe("done");
});

// containsDecoded searches PDF bytes the way the in-frame verifier does:
// raw, then every inflated stream, then hex-string tokens decoded to text
// (including UTF-16BE). Anything less misses hex-encoded text and compressed
// object streams entirely — the trap that makes a naive `grep` report a clean
// file that is still leaking.
async function containsDecoded(buf: Buffer, needle: string): Promise<boolean> {
  const zlib = await import("node:zlib");
  const latin = buf.toString("latin1");
  const scan = (s: string): boolean => {
    if (s.includes(needle)) return true;
    // Hex strings: <48656C6C6F> — also handle a UTF-16BE BOM.
    for (const m of s.matchAll(/<([0-9A-Fa-f]{4,})>/g)) {
      const bytes = Buffer.from(m[1], "hex");
      if (bytes.toString("latin1").includes(needle)) return true;
      if (bytes.length > 2 && bytes[0] === 0xfe && bytes[1] === 0xff) {
        if (bytes.subarray(2).swap16().toString("utf16le").includes(needle)) return true;
      }
    }
    return false;
  };
  if (scan(latin)) return true;
  for (const m of latin.matchAll(/stream\r?\n/g)) {
    const start = m.index! + m[0].length;
    const end = latin.indexOf("endstream", start);
    if (end < 0) continue;
    try {
      if (scan(zlib.inflateSync(buf.subarray(start, end)).toString("latin1"))) return true;
    } catch {
      /* not a flate stream (raw image data, etc.) — the raw pass covered it */
    }
  }
  return false;
}

// --- documents whose pages differ in size ------------------------------------

/** A PDF with one blank page per [width, height], in points. */
function mixedPdf(sizes: [number, number][]): Buffer {
  const kids = sizes.map((_, i) => `${i + 3} 0 R`).join(" ");
  const objs = [
    "<< /Type /Catalog /Pages 2 0 R >>",
    `<< /Type /Pages /Kids [${kids}] /Count ${sizes.length} >>`,
    ...sizes.map(([w, h]) => `<< /Type /Page /Parent 2 0 R /MediaBox [0 0 ${w} ${h}] >>`),
  ];
  let out = "%PDF-1.4\n";
  const at = objs.map((o, i) => {
    const pos = out.length;
    out += `${i + 1} 0 obj\n${o}\nendobj\n`;
    return pos;
  });
  const xref = out.length;
  out += `xref\n0 ${objs.length + 1}\n0000000000 65535 f \n`;
  out += at.map((p) => `${String(p).padStart(10, "0")} 00000 n \n`).join("");
  out += `trailer\n<< /Size ${objs.length + 1} /Root 1 0 R >>\nstartxref\n${xref}\n%%EOF\n`;
  return Buffer.from(out, "latin1");
}

async function openMixed(page: Page, sizes: [number, number][]) {
  await page.route("**/plugin/pdf/doc/**", (r) =>
    r.fulfill({ contentType: "application/pdf", body: mixedPdf(sizes) }),
  );
  await page.goto(PDF);
  await ready(page);
  return page.frameLocator("iframe");
}

/** Width over height of page n's slot. */
const slotRatio = (frame: ReturnType<Page["frameLocator"]>, n: number) =>
  frame.locator(`.pdf-page[data-page="${n}"]`).evaluate((el) => {
    const s = (el as HTMLElement).style;
    return parseFloat(s.width) / parseFloat(s.height);
  });

const pagesInViewDrawn = (frame: ReturnType<Page["frameLocator"]>) =>
  frame.locator("#pdf-scroll").evaluate((sc) => {
    const box = sc.getBoundingClientRect();
    const inView = [...sc.querySelectorAll(".pdf-page")].filter((p) => {
      const r = p.getBoundingClientRect();
      return r.bottom > box.top && r.top < box.bottom;
    });
    return inView.every((p) => p.querySelector(".pdf-page-placeholder")!.hasAttribute("hidden"));
  });

test("a page that search already loaded still gets its own size", async ({ page }) => {
  const sizes = Array.from({ length: 12 }, (_, i): [number, number] => (i === 9 ? [792, 400] : [612, 792]));
  const frame = await openMixed(page, sizes);
  // Indexing loads every page; page 10 is far from the viewport and not drawn.
  await frame.locator(".pdf-search-input").fill("nothing");
  await expect(frame.locator("#pdf-status")).toHaveText("No matches");

  await frame.locator(".pdf-page-input").fill("10");
  await frame.locator(".pdf-page-input").press("Enter");
  await expect(frame.locator('.pdf-page[data-page="10"] .pdf-page-placeholder')).toBeHidden();
  expect(await slotRatio(frame, 10)).toBeCloseTo(792 / 400, 1);
});

test("pages pulled into view by shorter neighbours are drawn without a scroll", async ({ page }) => {
  const sizes = Array.from({ length: 30 }, (_, i): [number, number] => (i === 0 ? [612, 792] : [612, 60]));
  const frame = await openMixed(page, sizes);
  await frame.locator(".pdf-page-input").fill("2");
  await frame.locator(".pdf-page-input").press("Enter");
  await expect.poll(() => pagesInViewDrawn(frame)).toBe(true);
});

test("fit width uses the real width of a page reached by scrolling", async ({ page }) => {
  const sizes = Array.from({ length: 12 }, (_, i): [number, number] => (i < 6 ? [612, 792] : [1224, 792]));
  const frame = await openMixed(page, sizes);
  await frame.locator("#pdf-scroll").evaluate((sc) => {
    const p = sc.querySelector<HTMLElement>('.pdf-page[data-page="9"]')!;
    sc.scrollTop += p.getBoundingClientRect().top - sc.getBoundingClientRect().top;
  });
  await expect
    .poll(() =>
      frame.locator("#pdf-scroll").evaluate((sc) => {
        const p = sc.querySelector<HTMLElement>('.pdf-page[data-page="9"]')!;
        const drawn = p.querySelector(".pdf-page-placeholder")!.hasAttribute("hidden");
        return drawn && p.offsetWidth <= sc.clientWidth;
      }),
    )
    .toBe(true);
  await expect.poll(() => pagesInViewDrawn(frame)).toBe(true);
});

test("thumbnails interrupted by closing the sidebar are drawn when it reopens", async ({ page }) => {
  // Close the sidebar in the same task that starts fetching a thumbnail's page:
  // the observer callback runs, then the toggle.
  await page.addInitScript(() => {
    const w = window as unknown as { __afterObserve?: () => void };
    const Native = window.IntersectionObserver;
    window.IntersectionObserver = class extends Native {
      constructor(cb: IntersectionObserverCallback, opts?: IntersectionObserverInit) {
        super((entries, self) => {
          cb(entries, self);
          const then = w.__afterObserve;
          w.__afterObserve = undefined;
          then?.();
        }, opts);
      }
    };
  });
  const sizes = Array.from({ length: 40 }, (): [number, number] => [612, 792]);
  const frame = await openMixed(page, sizes);
  const panel = frame.locator("#pdf-panel-thumbs");
  // An untouched canvas is 300 wide and an evicted one 0.
  const drawn = () =>
    panel.evaluate((p) => {
      const box = p.getBoundingClientRect();
      const seen = [...p.querySelectorAll(".pdf-thumb")].filter((t) => {
        const r = t.getBoundingClientRect();
        return r.bottom > box.top && r.top < box.bottom;
      });
      const widths = seen.map((t) => t.querySelector("canvas")!.width);
      return widths.length > 0 && widths.every((w) => w !== 300 && w > 0);
    });
  const toggle = frame.locator('[aria-label^="Toggle sidebar"]');
  await toggle.click();
  await expect.poll(drawn).toBe(true);

  // The last pages have not been loaded yet.
  await panel.evaluate((p) => {
    const btn = document.querySelector<HTMLElement>('[aria-label^="Toggle sidebar"]')!;
    (window as unknown as { __afterObserve?: () => void }).__afterObserve = () => btn.click();
    p.scrollTop = p.scrollHeight;
  });
  await expect(panel).toBeHidden();

  await toggle.click();
  await panel.evaluate((p) => (p.scrollTop = p.scrollHeight));
  await expect.poll(drawn).toBe(true);
  // The fetch that was cut short was for a thumbnail just above these.
  await panel.evaluate((p) => (p.scrollTop -= 400));
  await expect.poll(drawn).toBe(true);
});
