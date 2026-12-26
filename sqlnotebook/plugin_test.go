package sqlnotebook

import (
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/framework"
)

func newTestServer(t *testing.T, opts ...Option) (*httptest.Server, *Plugin) {
	t.Helper()
	p := New(opts...)
	app := framework.NewApp(framework.WithConfig(framework.AppConfig{Name: "sqlnotebook-test"}))
	app.RegisterPlugin(p)
	if err := app.InitPlugins(); err != nil {
		t.Fatalf("InitPlugins: %v", err)
	}
	srv := httptest.NewServer(app.Router())
	t.Cleanup(srv.Close)
	return srv, p
}

func mustGet(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func TestManifestValidatesAndCSPIsExactlyWasmUnsafeEval(t *testing.T) {
	m := New().Manifest()
	if err := m.Validate(); err != nil {
		t.Fatalf("manifest Validate: %v", err)
	}
	if !slices.Equal(m.CSP, []string{"'wasm-unsafe-eval'"}) || m.Entry != FrameHTMLURL ||
		m.Isolation != pluginhost.IsolationSandboxOpaque || m.SandboxString() != "allow-scripts" {
		t.Fatalf("unexpected manifest: %+v", m)
	}
}

func TestServedFrameHeaderCarriesWasmUnsafeEval(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithDemoPage())
	resp, body := mustGet(t, srv.URL+FrameHTMLURL)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("frame.html status=%d body=%q", resp.StatusCode, body)
	}
	csp := resp.Header.Get("Content-Security-Policy")
	scriptSrc := ""
	for _, d := range strings.Split(csp, ";") {
		if d = strings.TrimSpace(d); strings.HasPrefix(d, "script-src ") {
			scriptSrc = d
		}
	}
	tokens := strings.Fields(strings.TrimPrefix(scriptSrc, "script-src "))
	if scriptSrc == "" || !slices.Contains(tokens, "'wasm-unsafe-eval'") || slices.Contains(tokens, "'unsafe-eval'") || strings.Contains(csp, "'unsafe-eval'") {
		t.Fatalf("bad served CSP: %q", csp)
	}
}

func TestAssetSpecsDeclareAndServeContentTypes(t *testing.T) {
	byName := map[string]pluginhost.AssetSpec{}
	for _, spec := range assetSpecs() {
		if spec.ContentType == "" {
			t.Errorf("spec %q: empty ContentType", spec.Name)
			continue
		}
		byName[spec.Name] = spec
	}
	srv, _ := newTestServer(t, WithDevGrantAll(), WithDemoPage())
	var embedded []string
	if err := fs.WalkDir(framedAssets(), ".", func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			embedded = append(embedded, path)
		}
		return err
	}); err != nil || len(embedded) == 0 {
		t.Fatalf("walk embedded assets: count=%d err=%v", len(embedded), err)
	}
	for _, name := range embedded {
		spec, ok := byName[name]
		if !ok {
			t.Errorf("embedded asset %q has no AssetSpec", name)
			continue
		}
		resp, body := mustGet(t, srv.URL+RoutePrefix+"/"+name)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != spec.ContentType || len(body) == 0 {
			t.Errorf("%s: status=%d ct=%q want %q len=%d", name, resp.StatusCode, resp.Header.Get("Content-Type"), spec.ContentType, len(body))
		}
	}
	if resp, _ := mustGet(t, srv.URL+AdapterScriptURL); resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/javascript; charset=utf-8" {
		t.Errorf("%s: status=%d ct=%q", AdapterScriptURL, resp.StatusCode, resp.Header.Get("Content-Type"))
	}
}

func TestFramedCSPSealsNetworkAndSandbox(t *testing.T) {
	_, p := newTestServer(t, WithDevGrantAll(), WithDemoPage())
	if slices.Contains(p.Manifest().Sandbox, "allow-same-origin") || strings.Contains(p.Manifest().SandboxString(), "allow-same-origin") {
		t.Errorf("sandbox must never contain allow-same-origin: %+v", p.Manifest().Sandbox)
	}
}

func TestNewRejectsEmptySeed(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("New(WithSeed(\"\")) must panic")
		}
	}()
	New(WithSeed("   "))
}

func TestSeedOverrideAndDefault(t *testing.T) {
	if New(WithSeed("SELECT 1;")).Seed() != "SELECT 1;" || New().Seed() != DefaultSeed || !strings.Contains(DefaultSeed, "CREATE TABLE plugins") {
		t.Error("seed default/override mismatch")
	}
}

func TestDemoPageContainsMountAndBroker(t *testing.T) {
	_, p := newTestServer(t, WithDemoPage())
	page := string(p.renderDemo(httptest.NewRequest(http.MethodGet, DemoURL, nil)))
	if !strings.Contains(page, `data-fui-plugin="sqlnotebook"`) || !strings.Contains(page, `data-fui-plugin-doc=`) ||
		!strings.Contains(page, "CREATE TABLE plugins") || strings.Contains(page, "—") {
		t.Error("demo page missing expected mount/seed or contains em dash")
	}
	i1, i2 := strings.Index(page, `<script src="`+pluginhost.BrokerScriptURL+`"></script>`), strings.Index(page, `<script src="`+AdapterScriptURL+`"></script>`)
	if i1 < 0 || i2 < 0 || i2 < i1 {
		t.Errorf("script tags missing or out of order: broker=%d adapter=%d", i1, i2)
	}
}

func TestDemoPageMountsInsideTheEditorCard(t *testing.T) {
	_, p := newTestServer(t, WithDemoPage())
	page := string(p.renderDemo(httptest.NewRequest(http.MethodGet, DemoURL, nil)))
	card, mount, grid := strings.Index(page, `<section class="editor-card"`), strings.Index(page, `data-fui-plugin="sqlnotebook"`), strings.Index(page, `<section class="grid"`)
	if card < 0 || mount < 0 || grid < 0 || mount < card || mount > grid {
		t.Fatalf("bad page shape: card=%d mount=%d grid=%d", card, mount, grid)
	}
}

func TestDemoPageStatesTheBundledLibraryVersions(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("js", "package-lock.json"))
	if err != nil {
		t.Fatalf("read js/package-lock.json: %v", err)
	}
	var lock struct {
		Packages map[string]struct{ Version string } `json:"packages"`
	}
	if err := json.Unmarshal(raw, &lock); err != nil {
		t.Fatalf("parse js/package-lock.json: %v", err)
	}
	if pkg := lock.Packages["node_modules/sql.js"]; pkg.Version == "" || pkg.Version != SqlJsVersion {
		t.Errorf("SqlJsVersion=%q lock=%q", SqlJsVersion, pkg.Version)
	}
	wasm, err := fs.ReadFile(framedAssets(), "sql-wasm.wasm")
	if err != nil || !strings.Contains(string(wasm), SQLiteVersion) {
		t.Errorf("SQLiteVersion=%q not found in sql-wasm.wasm (err=%v)", SQLiteVersion, err)
	}
}
