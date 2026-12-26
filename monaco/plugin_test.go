package monaco

import (
	"context"
	"encoding/json"
	"fmt"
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
	app := framework.NewApp(framework.WithConfig(framework.AppConfig{Name: "monaco-test"}))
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
		{EditorHTMLURL, "text/html; charset=utf-8"},
		{EditorJSURL, "text/javascript; charset=utf-8"},
		{EditorCSSURL, "text/css; charset=utf-8"},
		{AdapterScriptURL, "text/javascript; charset=utf-8"},
		{ConfigScriptURL, "text/javascript; charset=utf-8"},
	} {
		resp, body := mustGet(t, srv.URL+c.path)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != c.wantCT || len(body) == 0 {
			t.Errorf("%s: status=%d ct=%q len=%d", c.path, resp.StatusCode, resp.Header.Get("Content-Type"), len(body))
		}
	}
}

func TestFramedAssetsCarryHeaderRelaxation(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithDemoPage())
	for _, path := range []string{EditorHTMLURL, EditorJSURL, EditorCSSURL} {
		resp, _ := mustGet(t, srv.URL+path)
		csp := resp.Header.Get("Content-Security-Policy")
		if !strings.Contains(csp, "frame-ancestors http") || strings.Contains(csp, "frame-ancestors 'none'") ||
			strings.Contains(csp, "script-src 'self'") || resp.Header.Get("Cross-Origin-Resource-Policy") != "cross-origin" {
			t.Errorf("%s: unexpected framed headers csp=%q corp=%q", path, csp, resp.Header.Get("Cross-Origin-Resource-Policy"))
		}
	}
	for _, path := range []string{AdapterScriptURL, ConfigScriptURL} {
		if resp, _ := mustGet(t, srv.URL+path); resp.Header.Get("Cross-Origin-Resource-Policy") == "cross-origin" {
			t.Errorf("%s: host-page script must NOT be CORP cross-origin", path)
		}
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
		"--color-", `data-fui-plugin="monaco"`, `data-fui-plugin-for="code,language"`,
		`<script src="` + pluginhost.BrokerScriptURL, `<script src="` + ConfigScriptURL, `<script src="` + AdapterScriptURL,
		`data-color-scheme="light"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("demo page missing %q", want)
		}
	}
}

func TestConfigScriptReflectsOptions(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithLanguage("go"), WithMinimap(), WithFontSize(18))
	_, got := mustGet(t, srv.URL+ConfigScriptURL)
	for _, want := range []string{"window.__gofastrMonacoConfig = ", `"language":"go"`, `"minimap":true`, `"fontSize":18`} {
		if !strings.Contains(got, want) {
			t.Errorf("config.js missing %q; body=%q", want, got)
		}
	}
}

func TestSaveRoundTripDevGrant(t *testing.T) {
	srv, p := newTestServer(t, WithDevGrantAll())
	code := "package main\n\nfunc main() { println(\"hi\") }"
	payload, _ := json.Marshal(map[string]any{
		"docId": "demo", "doc": map[string]string{"code": code, "language": "go"},
		"code": code, "language": "go", "schemaVersion": "monaco-v1",
	})
	resp, err := http.Post(srv.URL+SaveURL, "application/json", strings.NewReader(string(payload)))
	if err != nil {
		t.Fatalf("POST save: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save status=%d", resp.StatusCode)
	}
	docJSON, ok := p.LoadDoc(context.Background(), "demo")
	if !ok {
		t.Fatal("LoadDoc: doc missing after save")
	}
	var got savedDoc
	if err := json.Unmarshal([]byte(docJSON), &got); err != nil || got.Code != code || got.Language != "go" {
		t.Fatalf("LoadDoc mismatch: %+v err=%v raw=%q", got, err, docJSON)
	}
	if !strings.Contains(docJSON, `"code"`) || !strings.Contains(docJSON, `"language"`) || strings.Contains(docJSON, `"Code"`) || strings.Contains(docJSON, `"Language"`) {
		t.Errorf("LoadDoc JSON must use lowercase code/language keys; got %q", docJSON)
	}
}

func TestSaveConflictMapsTo409(t *testing.T) {
	for _, tc := range []struct {
		name     string
		saveErr  error
		wantCode int
		wantErr  string
	}{
		{"bare ErrConflict", ErrConflict, http.StatusConflict, "E_CONFLICT"},
		{"wrapped ErrConflict", fmt.Errorf("doc %q changed: %w", "demo", ErrConflict), http.StatusConflict, "E_CONFLICT"},
		{"other error stays 500", fmt.Errorf("disk full"), http.StatusInternalServerError, "E_SAVE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := newTestServer(t, WithDevGrantAll(), WithSaveHandler(func(context.Context, SaveRequest) error { return tc.saveErr }))
			resp, err := http.Post(srv.URL+SaveURL, "application/json", strings.NewReader(`{"docId":"demo","doc":{"code":"x","language":"plaintext"},"code":"x","language":"plaintext","schemaVersion":"monaco-v1"}`))
			if err != nil {
				t.Fatalf("POST save: %v", err)
			}
			var body struct{ Error string }
			_ = json.NewDecoder(resp.Body).Decode(&body)
			resp.Body.Close()
			if resp.StatusCode != tc.wantCode || body.Error != tc.wantErr {
				t.Errorf("got %d/%q, want %d/%q", resp.StatusCode, body.Error, tc.wantCode, tc.wantErr)
			}
		})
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
	req := httptest.NewRequest(http.MethodPost, SaveURL, strings.NewReader(`{"docId":"demo","doc":null,"code":"","language":"","schemaVersion":"monaco-v1"}`)).
		WithContext(auth.WithTokenScopes(context.Background(), []string{"posts:read"}))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	p.handleSave(rr, req)
	var body struct{ Error string }
	_ = json.NewDecoder(rr.Body).Decode(&body)
	if rr.Code != http.StatusForbidden || body.Error != "E_CAPABILITY_DENIED" {
		t.Fatalf("got %d/%q, want 403/E_CAPABILITY_DENIED", rr.Code, body.Error)
	}
}

func TestDemoPageStatesTheBundledMonacoVersion(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("js", "package.json"))
	if err != nil {
		t.Fatalf("read js/package.json: %v", err)
	}
	var pkg struct{ Dependencies map[string]string }
	if err := json.Unmarshal(raw, &pkg); err != nil {
		t.Fatalf("parse js/package.json: %v", err)
	}
	version := pkg.Dependencies["monaco-editor"]
	if version == "" || strings.ContainsAny(version, "^~*") {
		t.Fatalf("invalid pinned monaco-editor version %q", version)
	}
	_, p := newTestServer(t)
	body := string(p.renderDemo(httptest.NewRequest(http.MethodGet, "/monaco", nil)))
	if want := "monaco " + version; !strings.Contains(body, want) {
		var stale []string
		for _, m := range regexp.MustCompile(`monaco \d+\.\d+\.\d+[\w.-]*`).FindAllString(body, -1) {
			if m != "monaco "+Version {
				stale = append(stale, m)
			}
		}
		t.Errorf("demo page never names %q; stale=%v", want, stale)
	}
}
