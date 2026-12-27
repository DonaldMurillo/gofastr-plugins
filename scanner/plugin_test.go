package scanner

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/battery/auth"
	"github.com/DonaldMurillo/gofastr/framework"
)

func newTestServer(t *testing.T, opts ...Option) (*httptest.Server, *Plugin) {
	t.Helper()
	p := New(opts...)
	app := framework.NewApp(framework.WithConfig(framework.AppConfig{Name: "scanner-test"}))
	app.RegisterPlugin(p)
	if err := app.InitPlugins(); err != nil {
		t.Fatalf("InitPlugins: %v", err)
	}
	srv := httptest.NewServer(app.Router())
	t.Cleanup(srv.Close)
	return srv, p
}

func fullTestServer(t *testing.T) (*httptest.Server, *Plugin) {
	t.Helper()
	return newTestServer(t, WithDevGrantAll(), WithDemoPage())
}

func mustGet(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(raw)
}

func parseConfigScript(t *testing.T, body string) frameConfig {
	t.Helper()
	const prefix = "window.__gofastrScannerConfig = "
	if !strings.HasPrefix(body, prefix) {
		t.Fatalf("config.js does not publish the config global: %q", body)
	}
	trimmed := strings.TrimSuffix(strings.TrimPrefix(body, prefix), ";\n")
	var cfg frameConfig
	if err := json.Unmarshal([]byte(trimmed), &cfg); err != nil {
		t.Fatalf("config.js body is not JSON: %v (%q)", err, trimmed)
	}
	return cfg
}

func TestInitServesAssetsWithCorrectContentTypes(t *testing.T) {
	srv, _ := fullTestServer(t)
	for _, c := range []struct{ path, wantCT string }{
		{FrameHTMLURL, "text/html; charset=utf-8"},
		{ScanJSURL, "text/javascript; charset=utf-8"},
		{ScanCSSURL, "text/css; charset=utf-8"},
		{AdapterScriptURL, "text/javascript; charset=utf-8"},
		{ConfigScriptURL, "text/javascript; charset=utf-8"},
	} {
		resp, body := mustGet(t, srv.URL+c.path)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != c.wantCT {
			t.Errorf("%s: status=%d ct=%q want %q body=%s", c.path, resp.StatusCode, resp.Header.Get("Content-Type"), c.wantCT, body)
		}
	}
}

func TestFramedAssetsCarryHeaderRelaxation(t *testing.T) {
	srv, _ := fullTestServer(t)
	origin := strings.TrimSuffix(srv.URL, "/")
	for _, path := range []string{FrameHTMLURL, ScanJSURL, ScanCSSURL} {
		resp, _ := mustGet(t, srv.URL+path)
		csp := resp.Header.Get("Content-Security-Policy")
		if resp.StatusCode != http.StatusOK || !strings.Contains(csp, "connect-src 'none'") ||
			!strings.Contains(csp, "sandbox allow-scripts") || !strings.Contains(csp, "script-src "+origin) ||
			strings.Contains(csp, "'self'") || resp.Header.Get("Cross-Origin-Resource-Policy") == "" {
			t.Errorf("%s: unexpected framed headers status=%d csp=%q corp=%q", path, resp.StatusCode, csp, resp.Header.Get("Cross-Origin-Resource-Policy"))
		}
	}
}

func TestDemoRouteServes(t *testing.T) {
	srv, _ := fullTestServer(t)
	resp, body := mustGet(t, srv.URL+DemoURL)
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") ||
		!strings.Contains(resp.Header.Get("Content-Security-Policy"), "default-src 'self'") {
		t.Fatalf("demo status=%d ct=%q csp=%q body=%s", resp.StatusCode, resp.Header.Get("Content-Type"), resp.Header.Get("Content-Security-Policy"), body)
	}
}

func TestDemoRouteAbsentWithoutOption(t *testing.T) {
	srv, _ := newTestServer(t)
	if resp, _ := mustGet(t, srv.URL+DemoURL); resp.StatusCode != http.StatusNotFound {
		t.Errorf("demo status=%d, want 404 without WithDemoPage", resp.StatusCode)
	}
}

func TestConfigScriptCarriesConfiguredFormatsAndRate(t *testing.T) {
	srv, _ := newTestServer(t, WithFormats("EAN_13", "QR_CODE", "QR_CODE"), WithScanRate(2))
	_, body := mustGet(t, srv.URL+ConfigScriptURL)
	cfg := parseConfigScript(t, body)
	if strings.Join(cfg.Formats, ",") != "EAN_13,QR_CODE" || cfg.ScanRateHz != 2 {
		t.Errorf("unexpected config: %+v", cfg)
	}
}

func TestConfigScriptDefaultsAreComplete(t *testing.T) {
	srv, _ := newTestServer(t)
	_, body := mustGet(t, srv.URL+ConfigScriptURL)
	cfg := parseConfigScript(t, body)
	if len(cfg.Formats) == 0 || cfg.ScanRateHz != defaultScanRate {
		t.Errorf("unexpected default config: %+v", cfg)
	}
	for _, f := range cfg.Formats {
		if !knownFormats[f] {
			t.Errorf("config.js advertises unknown format %q", f)
		}
	}
}

func TestCapabilityGate(t *testing.T) {
	enforcing, granted := New(), New(WithDevGrantAll())
	reqWith := func(scopes ...string) *http.Request {
		return httptest.NewRequest(http.MethodGet, FrameHTMLURL, nil).WithContext(auth.WithTokenScopes(context.Background(), scopes))
	}
	deniedReq := reqWith("posts:read")
	if enforcing.allow(deniedReq, CapScanDecode) || !enforcing.allow(reqWith("scan:decode"), CapScanDecode) ||
		!enforcing.allow(reqWith("scan:*"), CapScanDecode) || !granted.allow(deniedReq, CapScanDecode) {
		t.Error("unexpected capability gate decision")
	}
}

func TestNewPanicsOnBadConfig(t *testing.T) {
	for _, c := range []struct {
		name string
		opts []Option
		want string
	}{
		{"unknown format", []Option{WithFormats("QR_CODES")}, "unknown barcode format"},
		{"rate too low", []Option{WithScanRate(-1)}, "scan rate out of range"},
		{"rate too high", []Option{WithScanRate(31)}, "scan rate out of range"},
	} {
		func() {
			defer func() {
				if msg, _ := recover().(string); !strings.Contains(msg, c.want) {
					t.Errorf("%s: panic=%q want %q", c.name, msg, c.want)
				}
			}()
			New(c.opts...)
		}()
	}
}

func TestManifestInvariants(t *testing.T) {
	_, p := fullTestServer(t)
	m := p.Manifest()
	if m.Isolation != pluginhost.IsolationSandboxOpaque || m.SandboxString() != "allow-scripts" ||
		m.Schema != SchemaVersion || m.Entry != FrameHTMLURL || m.MinHeight != "460px" || m.Title != "Barcode scanner" ||
		strings.Join(p.Capabilities(), ",") != "scan:decode,theme:read" {
		t.Fatalf("unexpected manifest/caps: %+v %v", m, p.Capabilities())
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestSupportedFormatsVocabulary(t *testing.T) {
	formats := SupportedFormats()
	if len(formats) == 0 {
		t.Fatal("no supported formats")
	}
	seen := map[string]bool{}
	for i, f := range formats {
		if f == "" || seen[f] || (i > 0 && formats[i-1] > f) {
			t.Fatalf("bad formats[%d]=%q in %v", i, f, formats)
		}
		seen[f] = true
	}
	if !seen["QR_CODE"] {
		t.Error("QR_CODE missing")
	}
}

func TestAdapterExposesDemoSurface(t *testing.T) {
	srv, _ := fullTestServer(t)
	_, js := mustGet(t, srv.URL+AdapterScriptURL)
	u, err := url.Parse(FrameHTMLURL)
	if err != nil {
		t.Fatalf("parse entry: %v", err)
	}
	for _, want := range []string{
		"window.__gofastrScannerDemo", "startCamera", "stopCamera", "scanSample", "scanImageFile", "lastResult",
		"__scannerReady", "__scannerCameraState", "__scannerFramesSent", "__scannerStats", "__scannerLastResult",
		"scanFrame", "frameDone", "scanResult", "scanStats", "__gofastrScannerConfig",
		"inFlight !== 0", "GRAYSCALE LUMINANCE", `"` + u.Path + `"`,
	} {
		if !strings.Contains(js, want) {
			t.Errorf("adapter.js missing %q", want)
		}
	}
}

func TestDemoPageStatesTheBundledDecoderVersion(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("js", "package.json"))
	if err != nil {
		t.Fatalf("read js/package.json: %v", err)
	}
	var pkg struct{ Dependencies, DevDependencies map[string]string }
	if err := json.Unmarshal(raw, &pkg); err != nil {
		t.Fatalf("parse js/package.json: %v", err)
	}
	pinned := pkg.Dependencies["@zxing/library"]
	if pinned == "" {
		pinned = pkg.DevDependencies["@zxing/library"]
	}
	if pinned == "" || strings.ContainsAny(pinned, "^~*") || ZxingVersion != pinned {
		t.Fatalf("pinned=%q ZxingVersion=%q", pinned, ZxingVersion)
	}
	_, p := fullTestServer(t)
	if body := string(p.renderDemo(httptest.NewRequest(http.MethodGet, DemoURL, nil))); !strings.Contains(body, "zxing "+pinned) {
		t.Errorf("demo page never states %q", "zxing "+pinned)
	}
}

func TestDemoPageMountsInsideTheEditorCard(t *testing.T) {
	_, p := fullTestServer(t)
	body := string(p.renderDemo(httptest.NewRequest(http.MethodGet, DemoURL, nil)))
	marker, chrome := strings.Index(body, "data-fui-plugin="), strings.Index(body, `class="editor-chrome"`)
	if marker < 0 || chrome < 0 || marker < chrome {
		t.Fatalf("bad mount ordering marker=%d chrome=%d", marker, chrome)
	}
	for _, id := range []string{"scan-camera", "scan-sample", "scan-file", "scan-result", "scan-camera-state"} {
		if !strings.Contains(body, `id="`+id+`"`) {
			t.Errorf("demo page missing #%s", id)
		}
	}
}
