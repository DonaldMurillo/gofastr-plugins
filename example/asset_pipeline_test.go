package main

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/DonaldMurillo/gofastr-plugins/calendar"
	"github.com/DonaldMurillo/gofastr-plugins/chart"
	"github.com/DonaldMurillo/gofastr-plugins/datagrid"
	"github.com/DonaldMurillo/gofastr-plugins/formbuilder"
	"github.com/DonaldMurillo/gofastr-plugins/genui"
	"github.com/DonaldMurillo/gofastr-plugins/geomap"
	"github.com/DonaldMurillo/gofastr-plugins/imageedit"
	"github.com/DonaldMurillo/gofastr-plugins/logstream"
	"github.com/DonaldMurillo/gofastr-plugins/mermaid"
	"github.com/DonaldMurillo/gofastr-plugins/monaco"
	"github.com/DonaldMurillo/gofastr-plugins/pdf"
	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr-plugins/richtext"
	"github.com/DonaldMurillo/gofastr-plugins/scanner"
	"github.com/DonaldMurillo/gofastr-plugins/sqlnotebook"
	"github.com/DonaldMurillo/gofastr-plugins/tour"
	"github.com/DonaldMurillo/gofastr-plugins/whiteboard"
	"github.com/DonaldMurillo/gofastr/core/router"
)

// TestAllPluginsServeImmutableHashedAssets verifies Wave 2 across every plugin
// mounted in the example app:
//   - Every framed plugin's adapter opens a content-hashed single-document frame
//     with manifest.cached, Cache-Control: public, max-age=31536000, immutable,
//     strict inline-script CSP hash(es), and zero external <script src>/<link>.
//   - Non-framed plugins (geomap, tour, richtext trusted) serve content-hashed
//     JS/CSS with Cache-Control: public, max-age=31536000, immutable.
//   - sqlnotebook serves content-hashed sql-wasm.<hash>.wasm immutably.
func TestAllPluginsServeImmutableHashedAssets(t *testing.T) {
	app, err := newApp()
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}
	rt := app.Router()

	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w
	}

	externalTagRe := regexp.MustCompile(`<script[^>]+src=|<link\b`)

	framedPlugins := []struct {
		name         string
		adapterURL   string
		frameURLRe   *regexp.Regexp
		wantHashes   int
		wantWasmEval bool
	}{
		{"richtext", richtext.BrokerScriptURL, regexp.MustCompile(`"/__gofastr/plugin/richtext/editor\.[0-9a-f]{16}\.html"`), 1, false},
		{"mermaid", mermaid.AdapterScriptURL, regexp.MustCompile(`"/__gofastr/plugin/mermaid/diagram\.[0-9a-f]{16}\.html"`), 1, false},
		{"monaco", monaco.AdapterScriptURL, regexp.MustCompile(`"/__gofastr/plugin/monaco/editor\.[0-9a-f]{16}\.html"`), 1, false},
		{"pdf", pdf.AdapterScriptURL, regexp.MustCompile(`"/__gofastr/plugin/pdf/viewer\.[0-9a-f]{16}\.html"`), 1, false},
		{"datagrid", datagrid.AdapterScriptURL, regexp.MustCompile(`"/__gofastr/plugin/datagrid/grid\.[0-9a-f]{16}\.html"`), 1, false},
		{"chart", chart.AdapterScriptURL, regexp.MustCompile(`"/__gofastr/plugin/chart/chart\.[0-9a-f]{16}\.html"`), 1, false},
		{"logstream", logstream.AdapterScriptURL, regexp.MustCompile(`"/__gofastr/plugin/logstream/term\.[0-9a-f]{16}\.html"`), 1, false},
		{"genui", genui.AdapterScriptURL, regexp.MustCompile(`"/__gofastr/plugin/genui/genui\.[0-9a-f]{16}\.html"`), 1, false},
		{"scanner", scanner.AdapterScriptURL, regexp.MustCompile(`"/__gofastr/plugin/scanner/scan\.[0-9a-f]{16}\.html"`), 1, false},
		{"whiteboard", whiteboard.AdapterScriptURL, regexp.MustCompile(`"/__gofastr/plugin/whiteboard/board\.[0-9a-f]{16}\.html"`), 1, false},
		{"calendar", calendar.AdapterScriptURL, regexp.MustCompile(`"/__gofastr/plugin/calendar/app\.[0-9a-f]{16}\.html"`), 1, false},
		{"imageedit", imageedit.AdapterScriptURL, regexp.MustCompile(`"/__gofastr/plugin/imageedit/editor\.[0-9a-f]{16}\.html"`), 1, false},
		{"formbuilder", formbuilder.AdapterScriptURL, regexp.MustCompile(`"/__gofastr/plugin/formbuilder/builder\.[0-9a-f]{16}\.html"`), 1, false},
		{"sqlnotebook", sqlnotebook.AdapterScriptURL, regexp.MustCompile(`"/frame\.[0-9a-f]{16}\.html"`), 2, true},
	}

	const wantCC = "public, max-age=31536000, immutable"

	for _, tc := range framedPlugins {
		t.Run(tc.name, func(t *testing.T) {
			aw := get(tc.adapterURL)
			if aw.Code != http.StatusOK {
				t.Fatalf("GET %s: status=%d", tc.adapterURL, aw.Code)
			}
			adapter := aw.Body.String()
			if !strings.Contains(adapter, "cached:") {
				t.Errorf("%s adapter missing manifest.cached flag", tc.name)
			}
			m := tc.frameURLRe.FindString(adapter)
			if m == "" {
				t.Fatalf("%s adapter does not reference content-hashed frame URL matching %s", tc.name, tc.frameURLRe)
			}
			frameURL := strings.Trim(m, `"`)
			if !strings.HasPrefix(frameURL, "/__gofastr/") {
				frameURL = sqlnotebook.RoutePrefix + frameURL
			}

			fw := get(frameURL)
			if fw.Code != http.StatusOK {
				t.Fatalf("GET %s: status=%d", frameURL, fw.Code)
			}
			if cc := fw.Header().Get("Cache-Control"); cc != wantCC {
				t.Errorf("GET %s: Cache-Control=%q, want %q", frameURL, cc, wantCC)
			}
			noComments := regexp.MustCompile(`(?s)<!--.*?-->`).ReplaceAll(fw.Body.Bytes(), nil)
			if externalTagRe.Match(noComments) {
				t.Errorf("GET %s: composed frame still contains external <script src> or <link>", frameURL)
			}
			csp := fw.Header().Get("Content-Security-Policy")
			if got := strings.Count(csp, "'sha256-"); got != tc.wantHashes {
				t.Errorf("GET %s: CSP has %d sha256 hashes, want %d: %q", frameURL, got, tc.wantHashes, csp)
			}
			if !strings.Contains(csp, "sandbox allow-scripts") || !strings.Contains(csp, "connect-src 'none'") {
				t.Errorf("GET %s: CSP weakened: %q", frameURL, csp)
			}
			if tc.wantWasmEval && !strings.Contains(csp, "'wasm-unsafe-eval'") {
				t.Errorf("GET %s: CSP missing 'wasm-unsafe-eval': %q", frameURL, csp)
			}
			t.Logf("%-12s %s (%d bytes, %d inline sha256 hash(es))", tc.name, frameURL, fw.Body.Len(), tc.wantHashes)
		})
	}

	// Non-framed plugins + sqlnotebook WASM.
	nonFramedPages := []struct {
		name    string
		pageURL string
		wantRe  []*regexp.Regexp
	}{
		{
			"geomap", geomap.DemoURL, []*regexp.Regexp{
				regexp.MustCompile(regexp.QuoteMeta(geomap.RoutePrefix) + `/map\.[0-9a-f]{16}\.js`),
				regexp.MustCompile(regexp.QuoteMeta(geomap.RoutePrefix) + `/map\.[0-9a-f]{16}\.css`),
			},
		},
		{
			"tour", tour.DemoURL, []*regexp.Regexp{
				regexp.MustCompile(`/__gofastr/plugin/tour/tour\.[0-9a-f]{16}\.js`),
			},
		},
		{
			"richtext-trusted", richtext.TrustedDemoURL, []*regexp.Regexp{
				regexp.MustCompile(`/__gofastr/plugin/richtext/editor-inline\.[0-9a-f]{16}\.js`),
				regexp.MustCompile(`/__gofastr/plugin/richtext/editor-scoped\.[0-9a-f]{16}\.css`),
			},
		},
	}

	for _, tc := range nonFramedPages {
		t.Run(tc.name, func(t *testing.T) {
			pw := get(tc.pageURL)
			if pw.Code != http.StatusOK {
				t.Fatalf("GET %s: status=%d", tc.pageURL, pw.Code)
			}
			html := pw.Body.String()
			for _, re := range tc.wantRe {
				u := re.FindString(html)
				if u == "" {
					t.Fatalf("%s page missing asset matching %s", tc.pageURL, re)
				}
				aw := get(u)
				if aw.Code != http.StatusOK || aw.Header().Get("Cache-Control") != wantCC {
					t.Errorf("GET %s: status=%d Cache-Control=%q, want 200 %q", u, aw.Code, aw.Header().Get("Cache-Control"), wantCC)
				}
				t.Logf("%-16s %s (%d bytes)", tc.name, u, aw.Body.Len())
			}
		})
	}
}

// discardResponseWriter implements http.ResponseWriter without buffering the
// response body so benchmarks isolate server-side serving allocations (fs.ReadFile
// per request vs AddBytes pre-loaded slice) rather than httptest.ResponseRecorder
// buffer growth.
type discardResponseWriter struct {
	header http.Header
	code   int
}

func (d *discardResponseWriter) Header() http.Header         { return d.header }
func (d *discardResponseWriter) WriteHeader(statusCode int)  { d.code = statusCode }
func (d *discardResponseWriter) Write(p []byte) (int, error) { return len(p), nil }

// BenchmarkAssetServeFSReadVsAddBytes compares per-request AssetSpec (fs.ReadFile
// on every HTTP request) against Wave 2's pre-loaded AddBytes immutable frame
// across real plugin routers.
func BenchmarkAssetServeFSReadVsAddBytes(b *testing.B) {
	app, err := newApp()
	if err != nil {
		b.Fatalf("newApp: %v", err)
	}
	appRT := app.Router()

	findHashed := func(adapterURL string, re *regexp.Regexp) string {
		w := httptest.NewRecorder()
		appRT.ServeHTTP(w, httptest.NewRequest(http.MethodGet, adapterURL, nil))
		m := re.FindString(w.Body.String())
		if m == "" {
			b.Fatalf("no hashed frame URL in %s", adapterURL)
		}
		return strings.Trim(m, `"`)
	}
	mermaidHashed := findHashed(mermaid.AdapterScriptURL, regexp.MustCompile(`"/__gofastr/plugin/mermaid/diagram\.[0-9a-f]{16}\.html"`))

	rec := httptest.NewRecorder()
	appRT.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, mermaidHashed, nil))
	mermaidBytes := append([]byte(nil), rec.Body.Bytes()...)

	// fstest.MapFS.ReadFile copies its backing slice on every call, matching
	// embed.FS.ReadFile (which converts string -> []byte per request).
	fsRT := router.New()
	fsSrv := pluginhost.NewAssetServer(fstest.MapFS{
		"diagram.html": {Data: mermaidBytes},
	}, "/bench", []pluginhost.AssetSpec{
		{Name: "diagram.html", ContentType: "text/html; charset=utf-8", Framed: true},
	})
	fsSrv.Register(fsRT)

	bytesRT := router.New()
	bytesSrv := pluginhost.NewAssetServer(nil, "/bench", nil)
	bytesSrv.AddBytes("/bench/diagram.hashed.html", "text/html; charset=utf-8", true, mermaidBytes,
		pluginhost.WithCache(pluginhost.CachePublicImmutable))
	bytesSrv.Register(bytesRT)

	b.Run("Before_AssetSpec_fsReadFile_3.4MB", func(b *testing.B) {
		req := httptest.NewRequest(http.MethodGet, "/bench/diagram.html", nil)
		dw := &discardResponseWriter{header: make(http.Header, 8)}
		b.ReportAllocs()
		b.SetBytes(int64(len(mermaidBytes)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			clear(dw.header)
			fsRT.ServeHTTP(dw, req)
		}
	})

	b.Run("After_AddBytes_Preloaded_3.4MB", func(b *testing.B) {
		req := httptest.NewRequest(http.MethodGet, "/bench/diagram.hashed.html", nil)
		dw := &discardResponseWriter{header: make(http.Header, 8)}
		b.ReportAllocs()
		b.SetBytes(int64(len(mermaidBytes)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			clear(dw.header)
			bytesRT.ServeHTTP(dw, req)
		}
	})

	b.Run("Before_AssetSpec_ResponseRecorder_3.4MB", func(b *testing.B) {
		req := httptest.NewRequest(http.MethodGet, "/bench/diagram.html", nil)
		b.ReportAllocs()
		b.SetBytes(int64(len(mermaidBytes)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			w := httptest.NewRecorder()
			fsRT.ServeHTTP(w, req)
		}
	})

	b.Run("After_AddBytes_ResponseRecorder_3.4MB", func(b *testing.B) {
		req := httptest.NewRequest(http.MethodGet, "/bench/diagram.hashed.html", nil)
		b.ReportAllocs()
		b.SetBytes(int64(len(mermaidBytes)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			w := httptest.NewRecorder()
			bytesRT.ServeHTTP(w, req)
		}
	})
}
