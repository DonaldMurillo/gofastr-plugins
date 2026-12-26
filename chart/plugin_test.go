package chart

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/battery/auth"
	"github.com/DonaldMurillo/gofastr/framework"
)

func newTestServer(t *testing.T, opts ...Option) (*httptest.Server, *Plugin) {
	t.Helper()
	p := New(opts...)
	app := framework.NewApp(framework.WithConfig(framework.AppConfig{Name: "chart-test"}))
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
		{ChartHTMLURL, "text/html; charset=utf-8"},
		{ChartJSURL, "text/javascript; charset=utf-8"},
		{ChartCSSURL, "text/css; charset=utf-8"},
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
	for _, path := range []string{ChartHTMLURL, ChartJSURL, ChartCSSURL} {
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
}

func TestDemoPageContainsSSRAndMount(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithDemoPage())
	resp, page := mustGet(t, srv.URL+DemoURL)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("demo status=%d ct=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	for _, want := range []string{
		"--color-", `data-fui-chart-ssr`, `class="gofastr-chart-svg"`, `data-axis="x"`, `data-axis="y"`,
		`data-fui-plugin="chart"`, `data-fui-plugin-for="chart_spec"`, `name="chart_spec"`,
		`<script src="` + pluginhost.BrokerScriptURL, `<script src="` + AdapterScriptURL, `data-color-scheme="light"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("demo page missing %q", want)
		}
	}
	if i, j := strings.Index(page, `data-fui-chart-ssr`), strings.Index(page, `data-fui-plugin="chart"`); i > j {
		t.Errorf("SSR wrapper at %d must precede mount marker at %d", i, j)
	}
}

func TestMountSSREscapesHostileSpec(t *testing.T) {
	spec := `{"schemaVersion":"chart-v1","type":"scatter","title":"T<ta> & \"q\"","series":[{"name":"<script>alert('x')</script> \"n\"","points":[{"x":0,"y":0},{"x":1,"y":1}]}]}`
	out := string(Mount(MountConfig{DocID: "demo", Spec: []byte(spec)}))
	if strings.Contains(out, "<script") || !strings.Contains(out, "&lt;script&gt;") || !strings.Contains(out, "&amp;") ||
		!strings.Contains(out, "&quot;") || !strings.Contains(out, `data-fui-chart-ssr`) || !strings.Contains(out, `data-fui-plugin="chart"`) {
		t.Errorf("hostile spec escaping failed: %s", out)
	}
}

func TestSaveRoundTripDevGrant(t *testing.T) {
	srv, p := newTestServer(t, WithDevGrantAll())
	payload, _ := json.Marshal(map[string]any{
		"docId": "demo", "schemaVersion": "chart-v1",
		"doc": map[string]any{
			"schemaVersion": "chart-v1", "type": "bar", "title": "Round trip",
			"series": []any{map[string]any{"name": "s", "points": []any{map[string]any{"x": 0, "y": 2}, map[string]any{"x": 1, "y": 5}}}},
		},
	})
	resp, err := http.Post(srv.URL+SaveURL, "application/json", strings.NewReader(string(payload)))
	if err != nil {
		t.Fatalf("POST save: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save status=%d", resp.StatusCode)
	}
	got, ok := p.LoadDoc(context.Background(), "demo")
	if !ok {
		t.Fatal("LoadDoc: doc missing after save")
	}
	var back struct{ SchemaVersion, Type string }
	if err := json.Unmarshal(got, &back); err != nil || back.SchemaVersion != "chart-v1" || back.Type != "bar" {
		t.Fatalf("saved doc=%+v err=%v", back, err)
	}
	if strings.Contains(string(Mount(MountConfig{Spec: got})), "gofastr-chart-error") {
		t.Error("saved doc fails to SSR-render")
	}
}

func TestSaveRejectsInvalidSpec(t *testing.T) {
	p := New(WithDevGrantAll())
	req := httptest.NewRequest(http.MethodPost, SaveURL, strings.NewReader(`{"docId":"demo","doc":{"type":"pie","series":[{"name":"x","points":[{"x":0,"y":0}]}]},"schemaVersion":"chart-v1"}`))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	p.handleSave(rr, req)
	var body struct{ Error string }
	_ = json.NewDecoder(rr.Body).Decode(&body)
	if rr.Code != http.StatusBadRequest || body.Error != "E_BAD_SPEC" {
		t.Fatalf("got %d/%q want 400/E_BAD_SPEC", rr.Code, body.Error)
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
	req := httptest.NewRequest(http.MethodPost, SaveURL, strings.NewReader(`{"docId":"demo","doc":null,"schemaVersion":"chart-v1"}`)).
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

func TestMountInvalidSpecDoesNotBreakThePage(t *testing.T) {
	out := string(Mount(MountConfig{Spec: []byte(`{"type":"nope"}`)}))
	if !strings.Contains(out, "gofastr-chart-error") || strings.Contains(out, "<script") {
		t.Errorf("unexpected invalid-spec mount: %s", out)
	}
	if !strings.Contains(string(Mount(MountConfig{})), "gofastr-chart-empty") {
		t.Error("empty spec should render the empty note")
	}
}
