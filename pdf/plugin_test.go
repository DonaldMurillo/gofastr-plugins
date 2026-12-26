package pdf

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/framework"
)

func newTestApp(t *testing.T, opts ...Option) (*framework.App, *Plugin) {
	t.Helper()
	p := New(opts...)
	app := framework.NewApp(framework.WithConfig(framework.AppConfig{Name: "pdf-test"}))
	app.RegisterPlugin(p)
	if err := app.InitPlugins(); err != nil {
		t.Fatalf("InitPlugins: %v", err)
	}
	return app, p
}

func newTestServer(t *testing.T, opts ...Option) (*httptest.Server, *Plugin) {
	t.Helper()
	app, p := newTestApp(t, opts...)
	srv := httptest.NewServer(app.Router())
	t.Cleanup(srv.Close)
	return srv, p
}

func httpGet(t *testing.T, url string) (*http.Response, []byte) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, body
}

func stubExportHandler(_ context.Context, _ ExportRequest) (string, error) {
	return "https://example/stored.pdf", nil
}

func TestInitServesAssetsWithCorrectContentTypes(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithDemoPage())
	for _, c := range []struct{ path, ct string }{
		{ViewerHTMLURL, "text/html; charset=utf-8"},
		{ViewerJSURL, "text/javascript; charset=utf-8"},
		{ViewerCSSURL, "text/css; charset=utf-8"},
		{AdapterScriptURL, "text/javascript; charset=utf-8"},
		{ConfigScriptURL, "text/javascript; charset=utf-8"},
		{SamplePDFURL, "application/pdf"},
	} {
		resp, body := httpGet(t, srv.URL+c.path)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != c.ct || len(body) == 0 {
			t.Errorf("%s: status=%d ct=%q len=%d", c.path, resp.StatusCode, resp.Header.Get("Content-Type"), len(body))
		}
	}
}

func TestFramedAssetsCarryHeaderRelaxation(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithDemoPage())
	for _, path := range []string{ViewerHTMLURL, ViewerJSURL, ViewerCSSURL} {
		resp, _ := httpGet(t, srv.URL+path)
		csp := resp.Header.Get("Content-Security-Policy")
		if !strings.Contains(csp, "frame-ancestors http") || !strings.Contains(csp, "sandbox allow-scripts") ||
			strings.Contains(csp, "allow-same-origin") || !strings.Contains(csp, "connect-src 'none'") ||
			resp.Header.Get("Cross-Origin-Resource-Policy") != "cross-origin" {
			t.Errorf("%s: csp=%q corp=%q", path, csp, resp.Header.Get("Cross-Origin-Resource-Policy"))
		}
	}
	for _, path := range []string{AdapterScriptURL, SamplePDFURL} {
		if resp, _ := httpGet(t, srv.URL+path); resp.Header.Get("Cross-Origin-Resource-Policy") == "cross-origin" {
			t.Errorf("%s: host-page asset must NOT be CORP cross-origin", path)
		}
	}
	if resp, _ := httpGet(t, srv.URL+pluginhost.BrokerScriptURL); resp.StatusCode != http.StatusOK {
		t.Errorf("broker status=%d", resp.StatusCode)
	}
}

func TestDemoPageContainsMountAndBroker(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithDemoPage())
	_, body := httpGet(t, srv.URL+DemoURL)
	html := string(body)
	for _, want := range []string{`data-fui-plugin="pdf"`, `src="` + pluginhost.BrokerScriptURL + `"`, `src="` + AdapterScriptURL + `"`} {
		if !strings.Contains(html, want) {
			t.Errorf("demo page missing %q", want)
		}
	}
}

type consoleCapture struct {
	mu                                sync.Mutex
	messages, errors, cspViol, except []string
}

func (c *consoleCapture) handle(ev any) {
	switch e := ev.(type) {
	case *runtime.EventConsoleAPICalled:
		text := remoteArgsToText(e.Args)
		c.mu.Lock()
		c.messages = append(c.messages, fmt.Sprintf("console.%s: %s", e.Type, text))
		if e.Type == "error" {
			c.errors = append(c.errors, text)
		}
		c.mu.Unlock()
	case *log.EventEntryAdded:
		if e.Entry.Source == log.EntrySourceSecurity || e.Entry.Source == log.EntrySourceViolation ||
			strings.Contains(strings.ToLower(e.Entry.Text), "content security policy") || strings.Contains(e.Entry.Text, "CSP") {
			c.mu.Lock()
			c.cspViol = append(c.cspViol, fmt.Sprintf("[%s/%s] %s", e.Entry.Source, e.Entry.Level, e.Entry.Text))
			c.mu.Unlock()
		}
	case *runtime.EventExceptionThrown:
		text := ""
		if e.ExceptionDetails != nil {
			text = e.ExceptionDetails.Text
			if e.ExceptionDetails.Exception != nil && e.ExceptionDetails.Exception.Description != "" {
				text = e.ExceptionDetails.Exception.Description
			}
		}
		c.mu.Lock()
		c.except = append(c.except, text)
		c.mu.Unlock()
	}
}

func (c *consoleCapture) snap() (msgs, errs, csp, exc []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.messages), slices.Clone(c.errors), slices.Clone(c.cspViol), slices.Clone(c.except)
}

func newChrome(t *testing.T) (context.Context, *consoleCapture) {
	t.Helper()
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(),
		append(chromedp.DefaultExecAllocatorOptions[:],
			chromedp.Flag("headless", true), chromedp.Flag("disable-gpu", true), chromedp.Flag("no-sandbox", true),
			chromedp.Flag("disable-site-isolation-trials", true),
			chromedp.Flag("disable-features", "IsolateOrigins,site-per-process"),
			chromedp.WindowSize(1280, 900), chromedp.WSURLReadTimeout(90*time.Second),
		)...)
	ctx, cancelCtx := chromedp.NewContext(allocCtx)
	t.Cleanup(func() { cancelCtx(); cancelAlloc() })
	if err := chromedp.Do(ctx); err != nil {
		t.Fatalf("chrome start: %v", err)
	}
	cap := &consoleCapture{}
	if err := chromedp.Listen(ctx, cap.handle); err != nil {
		t.Fatalf("listen: %v", err)
	}
	if _, err := chromedp.Call(ctx, log.Enable, cdp.Empty{}); err != nil {
		t.Fatalf("log.Enable: %v", err)
	}
	return ctx, cap
}

func remoteArgsToText(args []*runtime.RemoteObject) string {
	parts := make([]string, 0, len(args))
	for _, a := range args {
		if a == nil {
			continue
		}
		var v any
		switch {
		case a.Value != nil && json.Unmarshal(a.Value, &v) == nil:
			parts = append(parts, fmt.Sprint(v))
		case a.Description != "":
			parts = append(parts, a.Description)
		case a.Type != "":
			parts = append(parts, string(a.Type))
		}
	}
	return strings.Join(parts, " ")
}

func waitRendered(t *testing.T, ctx context.Context, cap *consoleCapture, label string) {
	t.Helper()
	const expr = `(function(){var f=document.querySelector('iframe');if(!f)return null;if(f.__pdfError)return{error:f.__pdfError};return{ready:!!f.__pdfRendered};})()`
	var ready map[string]any
	for deadline := time.Now().Add(25 * time.Second); time.Now().Before(deadline); time.Sleep(150 * time.Millisecond) {
		raw, err := chromedp.Run(ctx, chromedp.Evaluate[any](expr))
		if err != nil {
			t.Fatalf("poll evaluate: %v", err)
		}
		if m, ok := raw.(map[string]any); ok {
			if m["error"] != nil || m["ready"] == true {
				ready = m
				break
			}
		}
	}
	msgs, _, _, _ := cap.snap()
	if ready == nil {
		t.Fatalf("timeout waiting for %s\nstate:\n%s\nconsole:\n%s", label, frameDiagnostics(ctx), strings.Join(msgs, "\n"))
	}
	if e, _ := ready["error"].(string); e != "" {
		t.Fatalf("%s renderError: %s\nconsole:\n%s", label, e, strings.Join(msgs, "\n"))
	}
	if ready["ready"] != true {
		t.Fatalf("%s not ready: %v", label, ready)
	}
}

func frameDiagnostics(ctx context.Context) string {
	const expr = `(function(){var f=document.querySelector('iframe');var out={readyState:document.readyState,iframes:document.querySelectorAll('iframe').length,broker:typeof window.__gofastrPluginHost};if(!f)return out;var r=f.getBoundingClientRect();out.frame={ready:f.__pdfReady??null,rendered:f.__pdfRendered??null,error:f.__pdfError??null,rect:{top:r.top,left:r.left,width:r.width,height:r.height}};return out;})()`
	raw, err := chromedp.Run(ctx, chromedp.Evaluate[any](expr))
	if err != nil {
		return fmt.Sprintf("(diagnostics err: %v)", err)
	}
	b, _ := json.MarshalIndent(raw, "", "  ")
	return string(b)
}

func TestRenderInOpaqueFrame(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithDemoPage())
	ctx, cap := newChrome(t)
	if err := chromedp.Do(ctx, chromedp.Navigate(srv.URL+DemoURL)); err != nil {
		t.Fatalf("navigate: %v", err)
	}
	waitRendered(t, ctx, cap, "demo")

	var res struct {
		Text           string   `json:"text"`
		PageCount      float64  `json:"pageCount"`
		NonBlank       bool     `json:"nonBlank"`
		NonWhitePx     float64  `json:"nonWhitePixels"`
		CookieEmpty    bool     `json:"cookieEmpty"`
		ParentBlocked  bool     `json:"parentBlocked"`
		StorageBlocked bool     `json:"storageBlocked"`
		ClipboardWrite string   `json:"clipboardWrite"`
		Allowed        []string `json:"allowedFeatures"`
	}
	res, err := chromedp.Run(ctx, chromedp.Evaluate[struct {
		Text           string   `json:"text"`
		PageCount      float64  `json:"pageCount"`
		NonBlank       bool     `json:"nonBlank"`
		NonWhitePx     float64  `json:"nonWhitePixels"`
		CookieEmpty    bool     `json:"cookieEmpty"`
		ParentBlocked  bool     `json:"parentBlocked"`
		StorageBlocked bool     `json:"storageBlocked"`
		ClipboardWrite string   `json:"clipboardWrite"`
		Allowed        []string `json:"allowedFeatures"`
	}](`(function(){var f=document.querySelector('iframe'),p=f.__pdfProbes||{},c=f.__pdfCaps||{};return{text:f.__pdfText,pageCount:f.__pdfPageCount,nonBlank:f.__pdfNonBlank,nonWhitePixels:f.__pdfNonWhitePixels,cookieEmpty:!!p.cookieEmpty,parentBlocked:!!p.parentBlocked,storageBlocked:!!p.storageBlocked,clipboardWrite:c.clipboardWrite||'',allowedFeatures:c.allowedFeatures||[]};})()`))
	if err != nil {
		t.Fatalf("read stats: %v", err)
	}
	if !res.NonBlank || res.NonWhitePx == 0 || res.PageCount < 2 {
		t.Errorf("canvas/pages unexpected: nonBlank=%v px=%v pages=%v", res.NonBlank, res.NonWhitePx, res.PageCount)
	}
	if !res.CookieEmpty || !res.ParentBlocked || !res.StorageBlocked {
		t.Errorf("isolation probes failed: %+v", res)
	}
	if !strings.Contains(res.Text, "SPIKE_SECRET_ALPHA") {
		t.Errorf("text layer missing SPIKE_SECRET_ALPHA: %q", res.Text[:min(len(res.Text), 200)])
	}
	if slices.Contains(res.Allowed, "clipboard-write") || res.ClipboardWrite == "ok" {
		t.Errorf("clipboard-write should be blocked: allowed=%v write=%q", res.Allowed, res.ClipboardWrite)
	}
	time.Sleep(500 * time.Millisecond)
	_, errs, csp, exc := cap.snap()
	if len(csp) > 0 || len(errs) > 0 || len(exc) > 0 {
		t.Errorf("browser errors: csp=%v errs=%v exc=%v", csp, errs, exc)
	}
}

func TestDemoPageStatesTheBundledLibraryVersions(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("js", "package.json"))
	if err != nil {
		t.Fatalf("read js/package.json: %v", err)
	}
	var pkg struct {
		Dependencies    map[string]string `json:"dependencies"`
		DevDependencies map[string]string `json:"devDependencies"`
	}
	if err := json.Unmarshal(raw, &pkg); err != nil {
		t.Fatalf("parse package.json: %v", err)
	}
	for _, c := range []struct{ dep, val string }{{"pdfjs-dist", PdfjsVersion}, {"pdf-lib", PdfLibVersion}} {
		got := pkg.Dependencies[c.dep]
		if got == "" {
			got = pkg.DevDependencies[c.dep]
		}
		if got == "" || strings.ContainsAny(got, "^~*") || got != c.val {
			t.Errorf("%s: package.json=%q want exact %q", c.dep, got, c.val)
		}
	}
}

func TestDemoPageMountsInsideTheEditorCard(t *testing.T) {
	_, p := newTestApp(t, WithDevGrantAll(), WithDemoPage())
	body := string(p.renderDemo(httptest.NewRequest(http.MethodGet, DemoURL, nil)))
	marker, chrome := strings.Index(body, "data-fui-plugin="), strings.Index(body, `class="editor-chrome"`)
	if marker < 0 || chrome < 0 || marker < chrome {
		t.Fatalf("mount marker (%d) must follow editor-chrome (%d)", marker, chrome)
	}
	if b := strings.Index(body, `class="badges"`); b >= 0 {
		if end := strings.Index(body[b:], "</p>"); end >= 0 && marker > b && marker < b+end {
			t.Error("mount marker landed inside fact chips")
		}
	}
	if want := "pdf.js " + PdfjsVersion + " · pdf-lib " + PdfLibVersion; !strings.Contains(body, want) {
		t.Errorf("demo page missing %q", want)
	}
}

func TestModeEnforcement(t *testing.T) {
	saveBody := `{"docId":"d","doc":null,"schemaVersion":"pdf-v1"}`
	for _, c := range []struct {
		name, route, body, ct, wantCode string
		mode                            Mode
		redact                          bool
		want                            int
	}{
		{"view/save", SaveURL, saveBody, "application/json", "E_MODE_DENIED", ModeView, false, http.StatusForbidden},
		{"view/export", ExportURL, "x", "application/pdf", "E_MODE_DENIED", ModeView, false, http.StatusForbidden},
		{"annotate/save", SaveURL, saveBody, "application/json", "", ModeAnnotate, false, http.StatusOK},
		{"annotate/export", ExportURL, "x", "application/pdf", "", ModeAnnotate, false, http.StatusOK},
		{"annotate/export-redact", ExportURL, "x", "application/pdf", "E_MODE_DENIED", ModeAnnotate, true, http.StatusForbidden},
		{"redact/export-redact", ExportURL, "x", "application/pdf", "", ModeRedact, true, http.StatusOK},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv, _ := newTestServer(t, WithDevGrantAll(), WithMode(c.mode), WithExportHandler(stubExportHandler))
			req, _ := http.NewRequest(http.MethodPost, srv.URL+c.route, strings.NewReader(c.body))
			req.Header.Set("Content-Type", c.ct)
			if c.route == ExportURL {
				kind := ExportKindExport
				if c.redact {
					kind = ExportKindRedact
				}
				req.Header.Set("X-Export-Kind", kind)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("Do: %v", err)
			}
			raw, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			var got struct{ Error string }
			_ = json.Unmarshal(raw, &got)
			if resp.StatusCode != c.want || (c.wantCode != "" && got.Error != c.wantCode) {
				t.Errorf("got %d %q, want %d %q (body=%s)", resp.StatusCode, got.Error, c.want, c.wantCode, raw)
			}
		})
	}
}

func TestCapabilityEnforcement(t *testing.T) {
	for _, c := range []struct {
		name, method, route, body, kind string
		opts                            []Option
	}{
		{"save/no-document-write", http.MethodPost, SaveURL, `{"docId":"d","doc":null,"schemaVersion":"pdf-v1"}`, "", []Option{WithMode(ModeAnnotate), WithCapabilities("document:read", "theme:read")}},
		{"export/no-pdf-export", http.MethodPost, ExportURL, "x", ExportKindExport, []Option{WithMode(ModeAnnotate)}},
		{"doc/no-document-read", http.MethodGet, RoutePrefix + "/doc/scan-jpx", "", "", []Option{WithCapabilities("document:write", "theme:read")}},
	} {
		t.Run(c.name, func(t *testing.T) {
			app, _ := newTestApp(t, c.opts...)
			var body io.Reader
			if c.body != "" {
				body = strings.NewReader(c.body)
			}
			req := httptest.NewRequest(c.method, c.route, body)
			if c.method == http.MethodPost {
				req.Header.Set("Content-Type", "application/json")
			}
			if c.kind != "" {
				req.Header.Set("X-Export-Kind", c.kind)
			}
			rr := httptest.NewRecorder()
			app.Router().ServeHTTP(rr, req)
			var got struct{ Error string }
			_ = json.Unmarshal(rr.Body.Bytes(), &got)
			if rr.Code != http.StatusForbidden || got.Error != "E_CAPABILITY_DENIED" {
				t.Errorf("got %d %q, want 403 E_CAPABILITY_DENIED", rr.Code, got.Error)
			}
		})
	}
}

func TestMaxBytesRejection(t *testing.T) {
	big := bytes.Repeat([]byte("x"), 100)
	t.Run("doc", func(t *testing.T) {
		srv, _ := newTestServer(t, WithDevGrantAll(), WithMaxBytes(50), WithSource(func(context.Context, string) ([]byte, error) { return big, nil }))
		if resp, _ := httpGet(t, srv.URL+RoutePrefix+"/doc/anything"); resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Errorf("status=%d want 413", resp.StatusCode)
		}
	})
	t.Run("export", func(t *testing.T) {
		srv, _ := newTestServer(t, WithDevGrantAll(), WithMode(ModeAnnotate), WithMaxBytes(50), WithExportHandler(stubExportHandler))
		req, _ := http.NewRequest(http.MethodPost, srv.URL+ExportURL, bytes.NewReader(big))
		req.Header.Set("Content-Type", "application/pdf")
		req.Header.Set("X-Export-Kind", ExportKindExport)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do: %v", err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusRequestEntityTooLarge {
			t.Errorf("status=%d want 413", resp.StatusCode)
		}
	})
}

func TestSaveConflictMapsTo409(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		err        error
		status     int
	}{
		{"bare ErrConflict", "E_CONFLICT", ErrConflict, http.StatusConflict},
		{"wrapped ErrConflict", "E_CONFLICT", fmt.Errorf("changed: %w", ErrConflict), http.StatusConflict},
		{"other error stays 500", "E_SAVE", fmt.Errorf("disk full"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := newTestServer(t, WithDevGrantAll(), WithMode(ModeAnnotate), WithSaveHandler(func(context.Context, SaveRequest) error { return tc.err }))
			resp, err := http.Post(srv.URL+SaveURL, "application/json", strings.NewReader(`{"docId":"demo","doc":null,"schemaVersion":"pdf-v1"}`))
			if err != nil {
				t.Fatalf("POST: %v", err)
			}
			defer resp.Body.Close()
			var got struct{ Error string }
			_ = json.NewDecoder(resp.Body).Decode(&got)
			if resp.StatusCode != tc.status || got.Error != tc.code {
				t.Errorf("got %d %q, want %d %q", resp.StatusCode, got.Error, tc.status, tc.code)
			}
		})
	}
}

func TestModeRedactRequiresExportCapability(t *testing.T) {
	mustPanic := func(t *testing.T, fn func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic")
			}
		}()
		fn()
	}
	t.Run("redact without export panics", func(t *testing.T) { mustPanic(t, func() { _ = New(WithMode(ModeRedact)) }) })
	t.Run("redact with export handler is fine", func(t *testing.T) {
		p := New(WithMode(ModeRedact), WithExportHandler(stubExportHandler))
		if !p.Mode().allowsRedact() || !slices.Contains(p.Capabilities(), CapPDFExport) {
			t.Errorf("unexpected mode/caps: %v %v", p.Mode(), p.Capabilities())
		}
	})
	t.Run("redact with explicit cap is fine", func(t *testing.T) {
		p := New(WithMode(ModeRedact), WithCapabilities("document:read", "document:write", "theme:read", CapPDFExport))
		if !slices.Contains(p.Capabilities(), CapPDFExport) {
			t.Error("explicit pdf:export lost")
		}
	})
	t.Run("bad redact DPI panics", func(t *testing.T) { mustPanic(t, func() { _ = New(WithRedactDPI(10)) }) })
	t.Run("zero max bytes panics", func(t *testing.T) { mustPanic(t, func() { _ = New(WithMaxBytes(0)) }) })
}

func TestConfigScriptReflectsMode(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithMode(ModeAnnotate|ModeRedact), WithExportHandler(stubExportHandler))
	_, body := httpGet(t, srv.URL+ConfigScriptURL)
	got := string(body)
	for _, want := range []string{"window.__gofastrPdfConfig = ", `"mode":"redact"`, `"redactDPI":200`} {
		if !strings.Contains(got, want) {
			t.Errorf("config.js missing %q; body=%q", want, got)
		}
	}
}

func TestScannedDocumentRendering(t *testing.T) {
	for _, fx := range []struct{ name, id, path string }{
		{"jpx", "scan-jpx", filepath.Join("testdata", "scan-jpx.pdf")},
		{"jbig2", "scan-jbig2", filepath.Join("testdata", "scan-jbig2.pdf")},
	} {
		t.Run(fx.name, func(t *testing.T) {
			data, err := os.ReadFile(fx.path)
			if err != nil {
				t.Fatalf("read %s: %v", fx.path, err)
			}
			srv, _ := newTestServer(t, WithDevGrantAll(), WithDemoPage(), WithSource(func(_ context.Context, id string) ([]byte, error) {
				if id == fx.id {
					return data, nil
				}
				return nil, nil
			}))
			ctx, cap := newChrome(t)
			if err := chromedp.Do(ctx, chromedp.Navigate(srv.URL+DemoURL+"?doc="+fx.id)); err != nil {
				t.Fatalf("navigate: %v", err)
			}
			waitRendered(t, ctx, cap, fx.name)
			stats, err := chromedp.Run(ctx, chromedp.Evaluate[struct {
				NonBlank   bool    `json:"nonBlank"`
				NonWhitePx float64 `json:"nonWhitePixels"`
			}](`(function(){var f=document.querySelector('iframe');return{nonBlank:f.__pdfNonBlank,nonWhitePixels:f.__pdfNonWhitePixels};})()`))
			if err != nil || !stats.NonBlank || stats.NonWhitePx <= 10000 {
				t.Errorf("%s: err=%v nonBlank=%v px=%v", fx.name, err, stats.NonBlank, stats.NonWhitePx)
			}
		})
	}
}
