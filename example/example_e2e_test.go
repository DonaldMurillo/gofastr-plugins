package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

const (
	strictLatencyMS = 16.0
	hardCeilingMS   = 50.0
	tinyPNG         = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg=="
)

var everyElementDoc = `{"type":"doc","content":[` +
	`{"type":"heading","attrs":{"level":1},"content":[{"type":"text","text":"H1 Heading"}]},` +
	`{"type":"heading","attrs":{"level":2},"content":[{"type":"text","text":"H2 Heading"}]},` +
	`{"type":"heading","attrs":{"level":3},"content":[{"type":"text","text":"H3 Heading"}]},` +
	`{"type":"heading","attrs":{"level":4},"content":[{"type":"text","text":"H4 Heading"}]},` +
	`{"type":"heading","attrs":{"level":5},"content":[{"type":"text","text":"H5 Heading"}]},` +
	`{"type":"heading","attrs":{"level":6},"content":[{"type":"text","text":"H6 Heading"}]},` +
	`{"type":"paragraph","content":[` +
	`{"type":"text","marks":[{"type":"strong"}],"text":"bold "},` +
	`{"type":"text","marks":[{"type":"em"}],"text":"italic "},` +
	`{"type":"text","marks":[{"type":"underline"}],"text":"underline "},` +
	`{"type":"text","marks":[{"type":"strike"}],"text":"strike "},` +
	`{"type":"text","marks":[{"type":"code"}],"text":"code "},` +
	`{"type":"text","marks":[{"type":"link","attrs":{"href":"https://example.com","title":null}}],"text":"link "},` +
	`{"type":"text","marks":[{"type":"textColor","attrs":{"color":"red"}}],"text":"red "},` +
	`{"type":"text","marks":[{"type":"bgColor","attrs":{"color":"yellow"}}],"text":"highlight"}]},` +
	`{"type":"blockquote","content":[{"type":"paragraph","content":[{"type":"text","text":"A block quote."}]}]},` +
	`{"type":"code_block","attrs":{"language":"javascript"},"content":[{"type":"text","text":"const answer = 42;"}]},` +
	`{"type":"divider"},` +
	`{"type":"bullet_list","content":[{"type":"list_item","content":[{"type":"paragraph","content":[{"type":"text","text":"Bullet one"}]}]},{"type":"list_item","content":[{"type":"paragraph","content":[{"type":"text","text":"Bullet two"}]}]}]},` +
	`{"type":"ordered_list","attrs":{"start":1},"content":[{"type":"list_item","content":[{"type":"paragraph","content":[{"type":"text","text":"First"}]}]},{"type":"list_item","content":[{"type":"paragraph","content":[{"type":"text","text":"Second"}]}]}]},` +
	`{"type":"task_list","content":[{"type":"task_item","attrs":{"checked":true},"content":[{"type":"paragraph","content":[{"type":"text","text":"Done task"}]}]},{"type":"task_item","attrs":{"checked":false},"content":[{"type":"paragraph","content":[{"type":"text","text":"Todo task"}]}]}]},` +
	`{"type":"callout","attrs":{"variant":"info","icon":null},"content":[{"type":"paragraph","content":[{"type":"text","text":"Info callout"}]}]},` +
	`{"type":"callout","attrs":{"variant":"warn","icon":null},"content":[{"type":"paragraph","content":[{"type":"text","text":"Warning callout"}]}]},` +
	`{"type":"callout","attrs":{"variant":"success","icon":null},"content":[{"type":"paragraph","content":[{"type":"text","text":"Success callout"}]}]},` +
	`{"type":"callout","attrs":{"variant":"danger","icon":null},"content":[{"type":"paragraph","content":[{"type":"text","text":"Danger callout"}]}]},` +
	`{"type":"toggle","attrs":{"open":true},"content":[{"type":"toggle_summary","content":[{"type":"text","text":"Toggle summary"}]},{"type":"content","content":[{"type":"paragraph","content":[{"type":"text","text":"Toggle body content."}]}]}]},` +
	`{"type":"columns","attrs":{"count":2},"content":[{"type":"column","content":[{"type":"paragraph","content":[{"type":"text","text":"Left column"}]}]},{"type":"column","content":[{"type":"paragraph","content":[{"type":"text","text":"Right column"}]}]}]},` +
	`{"type":"table","content":[{"type":"table_row","content":[{"type":"table_header","attrs":{"colspan":1,"rowspan":1,"colwidth":null},"content":[{"type":"paragraph","content":[{"type":"text","text":"Name"}]}]},{"type":"table_header","attrs":{"colspan":1,"rowspan":1,"colwidth":null},"content":[{"type":"paragraph","content":[{"type":"text","text":"Role"}]}]}]},{"type":"table_row","content":[{"type":"table_cell","attrs":{"colspan":1,"rowspan":1,"colwidth":null},"content":[{"type":"paragraph","content":[{"type":"text","text":"Ada"}]}]},{"type":"table_cell","attrs":{"colspan":1,"rowspan":1,"colwidth":null},"content":[{"type":"paragraph","content":[{"type":"text","text":"Engineer"}]}]}]}]},` +
	`{"type":"image","attrs":{"src":"` + tinyPNG + `","alt":"tiny","title":null,"width":48}},` +
	`{"type":"paragraph","content":[{"type":"text","text":"— end —"}]}]}`

func newChrome(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(),
		append(chromedp.DefaultExecAllocatorOptions[:],
			chromedp.Flag("headless", true), chromedp.Flag("disable-gpu", true), chromedp.Flag("no-sandbox", true),
			chromedp.Flag("disable-site-isolation-trials", true), chromedp.Flag("disable-features", "IsolateOrigins,site-per-process"),
			chromedp.WSURLReadTimeout(90*time.Second), chromedp.WindowSize(1280, 900),
		)...,
	)
	ctx, cancelCtx := chromedp.NewContext(allocCtx)
	if err := chromedp.Do(ctx); err != nil {
		cancelCtx()
		cancelAlloc()
		t.Fatalf("chrome start (is Chrome installed?): %v", err)
	}
	return ctx, func() { cancelCtx(); cancelAlloc() }
}

func evalJSON(ctx context.Context, expr string, out any) error {
	raw, err := chromedp.Run(ctx, chromedp.Evaluate[json.RawMessage](expr))
	if err != nil {
		return err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return fmt.Errorf("expr returned null: %s", expr)
	}
	return json.Unmarshal(raw, out)
}

func pollTrue(ctx context.Context, expr string, timeout time.Duration) bool {
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if ok, _ := chromedp.Run(ctx, chromedp.Evaluate[bool](expr)); ok {
			return true
		}
	}
	return false
}

func saveDemoDoc(t *testing.T, baseURL, docJSON string) {
	t.Helper()
	payload := `{"docId":"demo","doc":` + docJSON + `,"markdown":"","schemaVersion":"richtext-v1"}`
	resp, err := http.Post(baseURL+"/__gofastr/plugin/richtext/save", "application/json", strings.NewReader(payload))
	if err != nil {
		t.Fatalf("save demo doc: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save demo doc: status %d", resp.StatusCode)
	}
}

func openRichtextReady(t *testing.T, resetDoc bool) (*httptest.Server, context.Context) {
	t.Helper()
	srv := startServer(t)
	t.Cleanup(srv.Close)
	if resetDoc {
		saveDemoDoc(t, srv.URL, `{"type":"doc","content":[{"type":"paragraph"}]}`)
	}
	ctx, cancel := newChrome(t)
	t.Cleanup(cancel)
	if err := chromedp.Do(ctx, chromedp.Navigate(srv.URL+"/richtext")); err != nil {
		t.Fatalf("navigate: %v", err)
	}
	if !pollTrue(ctx, `!!(document.querySelector('iframe') && document.querySelector('iframe').__richtextReady === true)`, 10*time.Second) {
		t.Fatal("editor iframe never signalled __richtextReady")
	}
	return srv, ctx
}

func waitEditorSettled(ctx context.Context, t *testing.T, timeout time.Duration) {
	t.Helper()
	const expr = `(()=>{const f=document.querySelector('iframe');return f?f.getBoundingClientRect().height:-1;})()`
	last, stable := -1.0, 0
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(150 * time.Millisecond) {
		h, err := chromedp.Run(ctx, chromedp.Evaluate[float64](expr))
		if err != nil {
			t.Fatalf("measuring editor iframe: %v", err)
		}
		if h > 0 && h == last {
			if stable++; stable >= 2 {
				return
			}
		} else {
			stable = 0
		}
		last = h
	}
	t.Fatalf("editor iframe never stopped resizing within %s (last %.0f)", timeout, last)
}

func editorPoint(ctx context.Context, t *testing.T, block, wantY string) []float64 {
	t.Helper()
	waitEditorSettled(ctx, t, 15*time.Second)
	var xy []float64
	err := evalJSON(ctx, fmt.Sprintf(`(()=>{
		const f = document.querySelector('iframe'); if (!f) return null;
		f.scrollIntoView({block:'%[1]s'}); const r = f.getBoundingClientRect(), x = r.x + r.width/2;
		const lo = Math.max(r.y, 0) + 4, hi = Math.min(r.bottom, innerHeight) - 8;
		if (!(hi > lo)) return null;
		let y = Math.min(Math.max(%[2]s, lo), hi);
		if (document.elementFromPoint(x, y) !== f) {
			let best = null;
			for (let p = lo; p < hi; p += 8) if (document.elementFromPoint(x, p) === f && (best === null || Math.abs(p-y) < Math.abs(best-y))) best = p;
			if (best === null) return null;
			y = best;
		}
		return [x, y];
	})()`, block, wantY), &xy)
	if err != nil || len(xy) != 2 {
		t.Fatalf("no unoccluded on-screen editor point: %v", err)
	}
	return xy
}

func editorClickXY(ctx context.Context, t *testing.T, topPad float64) []float64 {
	t.Helper()
	return editorPoint(ctx, t, "start", fmt.Sprintf("Math.max(r.y,0) + %f", topPad))
}

func editorClickXYFrac(ctx context.Context, t *testing.T, frac float64) []float64 {
	t.Helper()
	return editorPoint(ctx, t, "center", fmt.Sprintf("r.y + Math.min(r.height - 16, r.height * %f)", frac))
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

func focusAndType(t *testing.T, ctx context.Context, text string) {
	t.Helper()
	var xy []float64
	if err := evalJSON(ctx, `(()=>{const f=document.querySelector('iframe');f.scrollIntoView({block:'center'});const r=f.getBoundingClientRect();return [r.x+r.width/2, r.y + Math.min(r.height - 16, r.height*0.7)];})()`, &xy); err != nil || len(xy) != 2 {
		t.Fatalf("focus: iframe rect: %v", err)
	}
	if err := chromedp.Do(ctx, chromedp.MouseClickXY(xy[0], xy[1]), chromedp.Sleep(150*time.Millisecond), chromedp.KeyEvent(text)); err != nil {
		t.Fatalf("focus/type: %v", err)
	}
}

func typeManyForLatency(t *testing.T, ctx context.Context, n int) {
	t.Helper()
	var xy []float64
	_ = evalJSON(ctx, `(()=>{const f=document.querySelector('iframe');f.scrollIntoView({block:'center'});const r=f.getBoundingClientRect();return [r.x+r.width/2, r.y + Math.min(r.height - 16, r.height*0.7)];})()`, &xy)
	if len(xy) == 2 {
		_ = chromedp.Do(ctx, chromedp.MouseClickXY(xy[0], xy[1]), chromedp.Sleep(100*time.Millisecond))
	}
	for range n {
		_ = chromedp.Do(ctx, chromedp.KeyEvent("a"), chromedp.Sleep(6*time.Millisecond))
	}
	_ = chromedp.Do(ctx, chromedp.Sleep(300*time.Millisecond))
}

func testThemeSync(t *testing.T, ctx context.Context) {
	t.Helper()
	name, _ := chromedp.Run(ctx, chromedp.Evaluate[string](`(()=>{const cs=getComputedStyle(document.documentElement);for(const n of ['--color-accent','--color-primary','--color-background','--color-text']){if(cs.getPropertyValue(n).trim())return n;}return '';})()`))
	if name == "" {
		return
	}
	hostVal := func() string {
		v, _ := chromedp.Run(ctx, chromedp.Evaluate[string](fmt.Sprintf(`getComputedStyle(document.documentElement).getPropertyValue(%q).trim()`, name)))
		return v
	}
	var theme struct {
		Scheme string            `json:"scheme"`
		Sample map[string]string `json:"sample"`
	}
	if err := evalJSON(ctx, `document.querySelector('iframe').__richtextTheme`, &theme); err != nil {
		return
	}
	if fv, ok := theme.Sample[name]; ok && fv != hostVal() {
		t.Errorf("T6: light frame %s=%q host=%q", name, fv, hostVal())
	}
	if err := chromedp.Do(ctx, chromedp.Click(chromedp.ID("fui-scheme-toggle")), chromedp.Sleep(400*time.Millisecond)); err != nil {
		return
	}
	var theme2 struct {
		Scheme string            `json:"scheme"`
		Sample map[string]string `json:"sample"`
	}
	if err := evalJSON(ctx, `document.querySelector('iframe').__richtextTheme`, &theme2); err == nil {
		if fv, ok := theme2.Sample[name]; ok && fv != hostVal() {
			t.Errorf("T6: dark frame %s=%q host=%q", name, fv, hostVal())
		}
	}
}

func publishLatency(t *testing.T, p50, p99 float64, count int, verdict string) {
	t.Helper()
	path := os.Getenv("GITHUB_STEP_SUMMARY")
	if path == "" {
		return
	}
	if blob, err := json.Marshal(map[string]any{
		"p50": p50, "p99": p99, "count": count, "verdict": verdict,
		"hardCeilingMS": hardCeilingMS, "strictMS": strictLatencyMS,
		"sha": os.Getenv("GITHUB_SHA"), "runID": os.Getenv("GITHUB_RUN_ID"),
	}); err == nil {
		_ = os.WriteFile("latency-gate.json", blob, 0o644)
	}
	if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		defer f.Close()
		fmt.Fprintf(f, "### Phase 0 keystroke latency\n\n| p50 | p99 | samples | strict 16ms | hard ceiling %.0fms |\n|---|---|---|---|---|\n| %.2f ms | %.2f ms | %d | %s | %s |\n\n",
			hardCeilingMS, p50, p99, count, verdict, map[bool]string{true: "OVER", false: "ok"}[p99 > hardCeilingMS])
	}
}

func TestPhase0SmokeGate(t *testing.T) {
	_, ctx := openRichtextReady(t, false)
	if sandbox, err := chromedp.Run(ctx, chromedp.Evaluate[string](`document.querySelector('iframe').getAttribute('sandbox')`)); err != nil || sandbox != "allow-scripts" {
		t.Errorf("T1: sandbox=%q err=%v", sandbox, err)
	}
	if ok, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`document.querySelector('iframe').contentDocument === null`)); err != nil || !ok {
		t.Errorf("T2: contentDocument null=%v err=%v", ok, err)
	}
	var probes struct {
		CookieEmpty, ParentBlocked, StorageBlocked bool
	}
	if err := evalJSON(ctx, `document.querySelector('iframe').__richtextProbes`, &probes); err != nil || !probes.CookieEmpty || !probes.ParentBlocked || !probes.StorageBlocked {
		t.Errorf("T3: probes=%+v err=%v", probes, err)
	}
	typed := false
	for attempt := 0; attempt < 3 && !typed; attempt++ {
		focusAndType(t, ctx, "Hello world")
		typed = pollTrue(ctx, `(document.querySelector('input[name=body_json]')||{}).value && document.querySelector('input[name=body_json]').value.indexOf('Hello world') !== -1`, 5*time.Second)
	}
	if !typed {
		got, _ := chromedp.Run(ctx, chromedp.Evaluate[string](`(document.querySelector('input[name=body_json]')||{}).value||''`))
		t.Errorf("T4: typed text missing in body_json=%q", truncate(got, 200))
	}
	if md, _ := chromedp.Run(ctx, chromedp.Evaluate[string](`(document.querySelector('input[name=body_md]')||{}).value||''`)); !strings.Contains(md, "Hello world") {
		t.Errorf("T4: body_md missing text: %q", truncate(md, 200))
	}
	testThemeSync(t, ctx)
	typeManyForLatency(t, ctx, 130)
	if !pollTrue(ctx, `!!(document.querySelector('iframe').__richtextLastMetric && document.querySelector('iframe').__richtextLastMetric.count >= 100)`, 8*time.Second) {
		t.Fatal("T8: missing keystroke metric with count>=100")
	}
	var metric struct {
		P50, P99 float64
		Count    int
	}
	if err := evalJSON(ctx, `document.querySelector('iframe').__richtextLastMetric`, &metric); err != nil {
		t.Fatalf("T8: read metric: %v", err)
	}
	verdict := "PASS (≤16ms)"
	if metric.P99 > strictLatencyMS {
		verdict = "OVER strict 16ms target"
	}
	publishLatency(t, metric.P50, metric.P99, metric.Count, verdict)
	if metric.P99 > hardCeilingMS {
		t.Errorf("T8: p99=%.2fms exceeds %.0fms", metric.P99, hardCeilingMS)
	}
}

func TestEveryElement(t *testing.T) {
	dir := os.Getenv("SHOTS_DIR")
	srv := startServer(t)
	defer srv.Close()
	saveDemoDoc(t, srv.URL, everyElementDoc)
	ctx, cancel := newChrome(t)
	defer cancel()
	if err := chromedp.Do(ctx, chromedp.Navigate(srv.URL+"/richtext")); err != nil {
		t.Fatal(err)
	}
	if !pollTrue(ctx, `!!(document.querySelector('iframe') && document.querySelector('iframe').__richtextReady === true)`, 10*time.Second) {
		t.Fatal("editor never ready")
	}
	_ = chromedp.Do(ctx, chromedp.Sleep(1200*time.Millisecond))
	xy := editorClickXY(ctx, t, 62)
	_ = chromedp.Do(ctx, chromedp.MouseClickXY(xy[0], xy[1]), chromedp.Sleep(120*time.Millisecond), chromedp.KeyEvent(" "), chromedp.Sleep(600*time.Millisecond))
	js, _ := chromedp.Run(ctx, chromedp.Evaluate[string](`(document.querySelector('input[name=body_json]')||{}).value||''`))
	for _, n := range []string{"heading", "blockquote", "code_block", "divider", "bullet_list", "ordered_list", "task_list", "task_item", "callout", "toggle", "toggle_summary", "columns", "column", "table", "table_header", "table_cell", "image", "strong", "em", "underline", "strike", `"code"`, "link", "textColor", "bgColor"} {
		if !strings.Contains(js, n) {
			t.Errorf("body_json missing %s", n)
		}
	}
	if frameH, _ := chromedp.Run(ctx, chromedp.Evaluate[float64](`document.querySelector('iframe').getBoundingClientRect().height`)); frameH < 600 {
		t.Errorf("iframe height=%.0fpx, want > 600", frameH)
	}
	if dir == "" {
		return
	}
	for _, shot := range []struct{ file, url string }{{"every-editor.png", ""}, {"every-ssr.png", srv.URL + "/__gofastr/plugin/richtext/read?doc=demo"}} {
		if shot.url != "" {
			if err := chromedp.Do(ctx, chromedp.Navigate(shot.url), chromedp.Sleep(800*time.Millisecond)); err != nil {
				t.Fatal(err)
			}
		}
		buf, err := chromedp.Run(ctx, chromedp.FullScreenshot(92))
		if err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(dir+"/"+shot.file, buf, 0o644)
	}
}

func TestFullEditorBlocks(t *testing.T) {
	_, ctx := openRichtextReady(t, true)
	xy := editorClickXYFrac(ctx, t, 0.7)
	if err := chromedp.Do(ctx, chromedp.MouseClickXY(xy[0], xy[1]), chromedp.Sleep(150*time.Millisecond),
		chromedp.KeyEvent("# Big Heading"), chromedp.KeyEvent("\n"), chromedp.KeyEvent("- first item"), chromedp.KeyEvent("\n"),
		chromedp.KeyEvent("second item"), chromedp.Sleep(600*time.Millisecond)); err != nil {
		t.Fatalf("type: %v", err)
	}
	if !pollTrue(ctx, `(document.querySelector('input[name=body_json]')||{}).value && document.querySelector('input[name=body_json]').value.length > 20`, 4*time.Second) {
		t.Fatal("body_json never populated")
	}
	jsonVal, _ := chromedp.Run(ctx, chromedp.Evaluate[string](`document.querySelector('input[name=body_json]').value`))
	for _, want := range []string{`"heading"`, `"Big Heading"`, `"bullet_list"`, `"list_item"`, `"first item"`} {
		if !strings.Contains(jsonVal, want) {
			t.Errorf("body_json missing %s: %s", want, truncate(jsonVal, 600))
		}
	}
	if md, _ := chromedp.Run(ctx, chromedp.Evaluate[string](`(document.querySelector('input[name=body_md]')||{}).value||''`)); !strings.Contains(md, "# Big Heading") || !strings.Contains(md, "first item") {
		t.Errorf("markdown missing heading/list: %q", truncate(md, 300))
	}
}

func TestClickAnywhereToType(t *testing.T) {
	_, ctx := openRichtextReady(t, true)
	_ = chromedp.Do(ctx, chromedp.Sleep(500*time.Millisecond), chromedp.Evaluate[chromedp.Void](`document.querySelector('iframe').scrollIntoView({block:'center'})`), chromedp.Sleep(200*time.Millisecond))
	var xy []float64
	if err := evalJSON(ctx, `(()=>{const r=document.querySelector('iframe').getBoundingClientRect();return [r.x + r.width/2, r.y + r.height - 40];})()`, &xy); err != nil {
		t.Fatalf("rect: %v", err)
	}
	if err := chromedp.Do(ctx, chromedp.MouseClickXY(xy[0], xy[1]), chromedp.Sleep(150*time.Millisecond), chromedp.KeyEvent("typing works from a low click"), chromedp.Sleep(600*time.Millisecond)); err != nil {
		t.Fatalf("click/type: %v", err)
	}
	if !pollTrue(ctx, `(document.querySelector('input[name=body_json]')||{}).value && document.querySelector('input[name=body_json]').value.indexOf('typing works from a low click') !== -1`, 4*time.Second) {
		got, _ := chromedp.Run(ctx, chromedp.Evaluate[string](`(document.querySelector('input[name=body_json]')||{}).value||''`))
		t.Errorf("low click did not focus editor: %q", truncate(got, 200))
	}
}

func pressEnter(ctx context.Context) error {
	for _, typ := range []input.DispatchKeyEventType{input.DispatchKeyEventTypeRawKeyDown, input.DispatchKeyEventTypeKeyUp} {
		if _, err := chromedp.Call(ctx, input.DispatchKeyEvent, input.DispatchKeyEventParams{Type: typ, Key: "Enter", Code: "Enter", WindowsVirtualKeyCode: 13, NativeVirtualKeyCode: 13}); err != nil {
			return err
		}
	}
	return nil
}

func TestEditorUIGestures(t *testing.T) {
	_, ctx := openRichtextReady(t, true)
	xy := editorClickXY(ctx, t, 64)
	if err := chromedp.Do(ctx, chromedp.MouseClickXY(xy[0], xy[1]), chromedp.Sleep(200*time.Millisecond)); err != nil {
		t.Fatalf("focus: %v", err)
	}
	enter := chromedp.Func(func(ctx context.Context, _ *chromedp.Target) error { return pressEnter(ctx) })
	slashInsert := func(q string) {
		_ = chromedp.Do(ctx, chromedp.KeyEvent("/"), chromedp.Sleep(120*time.Millisecond), chromedp.KeyEvent(q), chromedp.Sleep(200*time.Millisecond), enter, chromedp.Sleep(300*time.Millisecond))
	}
	escapeLine := func() {
		_ = chromedp.Do(ctx, chromedp.KeyEvent(kb.ArrowDown), chromedp.KeyEvent(kb.ArrowDown), chromedp.KeyEvent(kb.End), chromedp.Sleep(60*time.Millisecond), enter, chromedp.Sleep(120*time.Millisecond))
	}
	slashInsert("callout")
	_ = chromedp.Do(ctx, chromedp.KeyEvent("Heads up — isolated editor."), chromedp.Sleep(150*time.Millisecond))
	escapeLine()
	slashInsert("table")
	escapeLine()
	slashInsert("code")
	_ = chromedp.Do(ctx, chromedp.KeyEvent("const answer = 42"), chromedp.Sleep(700*time.Millisecond))
	js, _ := chromedp.Run(ctx, chromedp.Evaluate[string](`(document.querySelector('input[name=body_json]')||{}).value||''`))
	for _, want := range []string{`"callout"`, `"table"`, `"table_header"`, `"table_cell"`, `"code_block"`, `const answer = 42`} {
		if !strings.Contains(js, want) {
			t.Errorf("editor UI missing %s", want)
		}
	}
}

func TestMermaidCanary(t *testing.T) {
	srv := startServer(t)
	defer srv.Close()
	ctx, cancel := newChrome(t)
	defer cancel()
	var mu sync.Mutex
	var errs []string
	if err := chromedp.Listen(ctx, func(ev any) {
		if e, ok := ev.(*runtime.EventConsoleAPICalled); ok && e.Type == "error" {
			var s string
			for _, a := range e.Args {
				if a.Value != nil {
					s += " " + string(a.Value)
				} else if a.Description != "" {
					s += " " + a.Description
				}
			}
			mu.Lock()
			errs = append(errs, s)
			mu.Unlock()
		}
	}); err != nil {
		t.Fatalf("listen: %v", err)
	}
	if _, err := chromedp.Call(ctx, runtime.Enable, cdp.Empty{}); err != nil {
		t.Fatalf("runtime.Enable: %v", err)
	}
	if err := chromedp.Do(ctx, chromedp.Navigate(srv.URL+"/mermaid")); err != nil {
		t.Fatalf("navigate: %v", err)
	}
	if !pollTrue(ctx, `!!(document.querySelector('iframe') && document.querySelector('iframe').__pluginReady === true)`, 12*time.Second) {
		t.Fatal("mermaid frame never signalled __pluginReady")
	}
	if sandbox, err := chromedp.Run(ctx, chromedp.Evaluate[string](`document.querySelector('iframe').getAttribute('sandbox')`)); err != nil || sandbox != "allow-scripts" {
		t.Errorf("mermaid sandbox=%q err=%v", sandbox, err)
	}
	var xy []float64
	if err := evalJSON(ctx, `(()=>{const r=document.querySelector('iframe').getBoundingClientRect();return [r.x+r.width/2, r.y+40];})()`, &xy); err != nil || len(xy) != 2 {
		t.Fatalf("mermaid rect: %v", err)
	}
	if err := chromedp.Do(ctx, chromedp.MouseClickXY(xy[0], xy[1]), chromedp.Sleep(150*time.Millisecond), chromedp.KeyEvent("\n\ngraph LR\n  A-->B-->C\n  A-->C\n"), chromedp.Sleep(1500*time.Millisecond)); err != nil {
		t.Fatalf("mermaid interaction: %v", err)
	}
	mu.Lock()
	captured := append([]string(nil), errs...)
	mu.Unlock()
	for _, e := range captured {
		le := strings.ToLower(e)
		if strings.Contains(le, "unsafe-eval") || strings.Contains(le, "content security policy") || strings.Contains(le, "eval") || strings.Contains(le, "securityerror") {
			t.Errorf("mermaid CSP/eval error: %s", e)
		}
	}
}

func TestDogfoodScreenshots(t *testing.T) {
	if os.Getenv("SHOTS") == "" {
		t.Skip("set SHOTS=1 to capture dogfood screenshots")
	}
	dir := os.Getenv("SHOTS_DIR")
	if dir == "" {
		dir = "."
	}
	srv := startServer(t)
	defer srv.Close()
	ctx, cancel := newChrome(t)
	defer cancel()
	for _, s := range []struct{ name, url, prep string }{
		{"editor-light.png", "/richtext", ""},
		{"editor-dark.png", "/richtext", `document.getElementById('fui-scheme-toggle').click()`},
		{"mermaid-light.png", "/mermaid", ""},
	} {
		steps := []chromedp.Action[chromedp.Void]{chromedp.Navigate(srv.URL + s.url), chromedp.Sleep(3500 * time.Millisecond)}
		if s.prep != "" {
			steps = append(steps, chromedp.Evaluate[chromedp.Void](s.prep), chromedp.Sleep(1200*time.Millisecond))
		}
		if err := chromedp.Do(ctx, steps...); err != nil {
			t.Errorf("%s: %v", s.name, err)
			continue
		}
		buf, err := chromedp.Run(ctx, chromedp.FullScreenshot(90))
		if err != nil {
			t.Errorf("%s: %v", s.name, err)
			continue
		}
		if err := os.WriteFile(dir+"/"+s.name, buf, 0o644); err != nil {
			t.Errorf("write %s: %v", s.name, err)
		}
	}
}
