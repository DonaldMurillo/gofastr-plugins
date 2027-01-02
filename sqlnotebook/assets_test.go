package sqlnotebook

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestFrameAndWasmAreImmutableCachedAssets(t *testing.T) {
	app, _ := newTestApp(t, WithDevGrantAll(), WithDemoPage())
	rt := app.Router()

	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rt.ServeHTTP(w, req)
		return w
	}

	frame := composeFrame()

	// 1. Composed frame: single HTML document with both scripts inlined,
	//    immutable cache posture, both sha256 CSP hashes, and 'wasm-unsafe-eval'.
	w := get(frame.url)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s: status=%d", frame.url, w.Code)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Errorf("GET %s: Cache-Control=%q, want immutable", frame.url, cc)
	}
	noComments := regexp.MustCompile(`(?s)<!--.*?-->`).ReplaceAll(w.Body.Bytes(), nil)
	if regexp.MustCompile(`<script[^>]+src=|<link\b`).Match(noComments) {
		t.Errorf("GET %s: composed frame still references external scripts or stylesheets", frame.url)
	}
	csp := w.Header().Get("Content-Security-Policy")
	if got := strings.Count(csp, "'sha256-"); got != 2 {
		t.Errorf("GET %s: CSP has %d sha256 inline-script hashes, want 2: %q", frame.url, got, csp)
	}
	if !strings.Contains(csp, "'wasm-unsafe-eval'") {
		t.Errorf("GET %s: CSP missing 'wasm-unsafe-eval': %q", frame.url, csp)
	}
	if !strings.Contains(csp, "connect-src 'none'") {
		t.Errorf("GET %s: CSP missing connect-src 'none': %q", frame.url, csp)
	}

	// 2. Content-hashed WASM binary: immutable cache posture + application/wasm.
	ww := get(frame.wasmURL)
	if ww.Code != http.StatusOK {
		t.Fatalf("GET %s: status=%d", frame.wasmURL, ww.Code)
	}
	if ct := ww.Header().Get("Content-Type"); ct != "application/wasm" {
		t.Errorf("GET %s: Content-Type=%q, want application/wasm", frame.wasmURL, ct)
	}
	if cc := ww.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Errorf("GET %s: Cache-Control=%q, want immutable", frame.wasmURL, cc)
	}

	// 3. Adapter references both hashed URLs, enables manifest.cached, and memoizes WASM fetch.
	aw := get(AdapterScriptURL)
	if aw.Code != http.StatusOK {
		t.Fatalf("GET %s: status=%d", AdapterScriptURL, aw.Code)
	}
	adapter := aw.Body.String()
	frameSuffix := strings.TrimPrefix(frame.url, RoutePrefix)
	wasmSuffix := strings.TrimPrefix(frame.wasmURL, RoutePrefix)
	if !strings.Contains(adapter, `"`+frameSuffix+`"`) || strings.Contains(adapter, `ROUTE_PREFIX + "/frame.html"`) {
		t.Errorf("adapter.js does not open cached frame %q", frameSuffix)
	}
	if !strings.Contains(adapter, `"`+wasmSuffix+`"`) || strings.Contains(adapter, `ROUTE_PREFIX + "/sql-wasm.wasm"`) {
		t.Errorf("adapter.js does not fetch cached wasm %q", wasmSuffix)
	}
	if !strings.Contains(adapter, "cached:") {
		t.Error("adapter.js manifest missing cached flag")
	}
	if !strings.Contains(adapter, "wasmPromise") || !strings.Contains(adapter, ".slice(0)") {
		t.Error("adapter.js missing memoized wasmPromise with .slice(0) copy")
	}
}
