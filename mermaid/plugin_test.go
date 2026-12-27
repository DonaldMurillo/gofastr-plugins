package mermaid

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/battery/auth"
	"github.com/DonaldMurillo/gofastr/framework"
)

func newTestServer(t *testing.T, opts ...Option) (*httptest.Server, *Plugin) {
	t.Helper()
	p := New(opts...)
	app := framework.NewApp(framework.WithConfig(framework.AppConfig{Name: "mermaid-test"}))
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

func TestInitServesAssetsWithCorrectContentTypes(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithDemoPage())
	for _, c := range []struct{ path, wantCT string }{
		{DiagramHTMLURL, "text/html; charset=utf-8"},
		{DiagramJSURL, "text/javascript; charset=utf-8"},
		{DiagramCSSURL, "text/css; charset=utf-8"},
		{AdapterScriptURL, "text/javascript; charset=utf-8"},
	} {
		resp, body := mustGet(t, srv.URL+c.path)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != c.wantCT || len(body) == 0 {
			t.Errorf("%s: status=%d ct=%q len=%d", c.path, resp.StatusCode, resp.Header.Get("Content-Type"), len(body))
		}
	}
}

func TestFramedAssetsCarryHeaderRelaxation(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithDemoPage())
	for _, path := range []string{DiagramHTMLURL, DiagramJSURL, DiagramCSSURL} {
		resp, _ := mustGet(t, srv.URL+path)
		csp := resp.Header.Get("Content-Security-Policy")
		if !strings.Contains(csp, "frame-ancestors http") || strings.Contains(csp, "frame-ancestors 'none'") ||
			strings.Contains(csp, "script-src 'self'") || resp.Header.Get("Cross-Origin-Resource-Policy") != "cross-origin" {
			t.Errorf("%s: unexpected framed headers csp=%q corp=%q", path, csp, resp.Header.Get("Cross-Origin-Resource-Policy"))
		}
	}
	if resp, _ := mustGet(t, srv.URL+AdapterScriptURL); resp.Header.Get("Cross-Origin-Resource-Policy") == "cross-origin" {
		t.Error("host-page adapter must NOT be CORP cross-origin")
	}
	if resp, _ := mustGet(t, srv.URL+pluginhost.BrokerScriptURL); resp.StatusCode != http.StatusOK {
		t.Errorf("pluginhost broker status=%d", resp.StatusCode)
	}
}

func TestDemoPageContainsTokensMarkerAndBroker(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithDemoPage())
	resp, page := mustGet(t, srv.URL+DemoURL)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("demo status=%d ct=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	for _, want := range []string{
		"--color-", `data-fui-plugin="mermaid"`, `data-fui-plugin-for="diagram_source"`,
		`<script src="` + pluginhost.BrokerScriptURL, `<script src="` + AdapterScriptURL, `data-color-scheme="light"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("demo page missing %q", want)
		}
	}
}

func TestSaveRoundTripDevGrant(t *testing.T) {
	srv, p := newTestServer(t, WithDevGrantAll())
	source := "graph TD\n    A --> B"
	payload, _ := json.Marshal(map[string]any{
		"docId": "demo", "doc": map[string]string{"source": source}, "source": source, "schemaVersion": "mermaid-v1",
	})
	resp, err := http.Post(srv.URL+SaveURL, "application/json", strings.NewReader(string(payload)))
	if err != nil {
		t.Fatalf("POST save: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save status=%d", resp.StatusCode)
	}
	if got, ok := p.LoadDoc(context.Background(), "demo"); !ok || got != source {
		t.Fatalf("LoadDoc=(%q, %v) want (%q, true)", got, ok, source)
	}
}

func TestCapabilityGate(t *testing.T) {
	enforcing, granted := New(), New(WithDevGrantAll())
	deniedReq := httptest.NewRequest(http.MethodPost, SaveURL, nil).WithContext(auth.WithTokenScopes(context.Background(), []string{"posts:read"}))
	if enforcing.allow(deniedReq, "document:write") || !granted.allow(deniedReq, "document:write") {
		t.Error("unexpected capability gate decision")
	}
}

func TestSaveDeniedWithoutCapability(t *testing.T) {
	p := New()
	req := httptest.NewRequest(http.MethodPost, SaveURL, strings.NewReader(`{"docId":"demo","doc":null,"source":"","schemaVersion":"mermaid-v1"}`)).
		WithContext(auth.WithTokenScopes(context.Background(), []string{"posts:read"}))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	p.handleSave(rr, req)
	var body struct{ Error string }
	_ = json.NewDecoder(rr.Body).Decode(&body)
	if rr.Code != http.StatusForbidden || body.Error != "E_CAPABILITY_DENIED" {
		t.Fatalf("got %d/%q want 403/E_CAPABILITY_DENIED", rr.Code, body.Error)
	}
}

func TestDemoPageStatesTheBundledMermaidVersion(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("js", "package.json"))
	if err != nil {
		t.Fatalf("read js/package.json: %v", err)
	}
	var pkg struct{ Dependencies map[string]string }
	if err := json.Unmarshal(raw, &pkg); err != nil {
		t.Fatalf("parse js/package.json: %v", err)
	}
	version := pkg.Dependencies["mermaid"]
	if version == "" || strings.ContainsAny(version, "^~*") {
		t.Fatalf("invalid pinned mermaid version %q", version)
	}
	_, p := newTestServer(t)
	body := string(p.renderDemo(httptest.NewRequest(http.MethodGet, "/mermaid", nil)))
	if want := "mermaid " + version; strings.Count(body, want) != 2 {
		var stale []string
		for _, m := range regexp.MustCompile(`mermaid \d+\.\d+\.\d+[\w.-]*`).FindAllString(body, -1) {
			if m != want && m != "mermaid "+Version {
				stale = append(stale, m)
			}
		}
		t.Errorf("demo page names %q %d times, want 2; stale=%v", want, strings.Count(body, want), stale)
	}
}
