package richtext

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/battery/auth"
	"github.com/DonaldMurillo/gofastr/framework"
)

var onePixelPNG = []byte{
	0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00, 0x00, 0x0D,
	0x49, 0x48, 0x44, 0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1F, 0x15, 0xC4, 0x89, 0x00, 0x00, 0x00,
	0x0A, 0x49, 0x44, 0x41, 0x54, 0x78, 0x9C, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0D, 0x0A, 0x2D, 0xB4, 0x00, 0x00, 0x00, 0x00, 0x49,
	0x45, 0x4E, 0x44, 0xAE, 0x42, 0x60, 0x82,
}

func newTestServer(t *testing.T, opts ...Option) (*httptest.Server, *Plugin) {
	t.Helper()
	p := New(opts...)
	app := framework.NewApp(framework.WithConfig(framework.AppConfig{Name: "richtext-test"}))
	app.RegisterPlugin(p)
	if err := app.InitPlugins(); err != nil {
		t.Fatalf("InitPlugins: %v", err)
	}
	srv := httptest.NewServer(app.Router())
	t.Cleanup(srv.Close)
	return srv, p
}

func httpGet(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func postUpload(t *testing.T, url string, data []byte, headers map[string]string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, bytes.NewReader(data))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST upload: %v", err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func TestInitServesAssetsWithCorrectContentTypes(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithDemoPage())
	for _, c := range []struct{ path, ct string }{
		{EditorHTMLURL, "text/html; charset=utf-8"},
		{EditorJSURL, "text/javascript; charset=utf-8"},
		{EditorCSSURL, "text/css; charset=utf-8"},
		{BrokerScriptURL, "text/javascript; charset=utf-8"},
	} {
		resp, body := httpGet(t, srv.URL+c.path)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != c.ct || body == "" {
			t.Errorf("%s: status=%d ct=%q len=%d", c.path, resp.StatusCode, resp.Header.Get("Content-Type"), len(body))
		}
	}
}

func TestFramedAssetsCarryHeaderRelaxation(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithDemoPage())
	for _, path := range []string{EditorHTMLURL, EditorJSURL, EditorCSSURL} {
		resp, _ := httpGet(t, srv.URL+path)
		csp := resp.Header.Get("Content-Security-Policy")
		if !strings.Contains(csp, "frame-ancestors http") || strings.Contains(csp, "frame-ancestors 'none'") ||
			strings.Contains(csp, "script-src 'self'") || resp.Header.Get("Cross-Origin-Resource-Policy") != "cross-origin" {
			t.Errorf("%s: csp=%q corp=%q", path, csp, resp.Header.Get("Cross-Origin-Resource-Policy"))
		}
	}
	if resp, _ := httpGet(t, srv.URL+BrokerScriptURL); resp.Header.Get("Cross-Origin-Resource-Policy") == "cross-origin" {
		t.Error("host-page broker must NOT be CORP cross-origin")
	}
	if resp, _ := httpGet(t, srv.URL+pluginhost.BrokerScriptURL); resp.StatusCode != http.StatusOK {
		t.Errorf("pluginhost broker status=%d", resp.StatusCode)
	}
}

func TestDemoPageContainsTokensMarkerAndBroker(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithDemoPage())
	resp, page := httpGet(t, srv.URL+DemoURL)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("demo status=%d ct=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	for _, want := range []string{"--color-", `data-fui-plugin="richtext"`, `data-fui-plugin-for="body_json,body_md"`,
		`<script src="` + pluginhost.BrokerScriptURL, `<script src="` + BrokerScriptURL, `data-color-scheme="light"`} {
		if !strings.Contains(page, want) {
			t.Errorf("demo page missing %q", want)
		}
	}
}

func TestSaveRoundTripDevGrant(t *testing.T) {
	srv, p := newTestServer(t, WithDevGrantAll())
	doc := `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"hi"}]}]}`
	resp, err := http.Post(srv.URL+SaveURL, "application/json", strings.NewReader(`{"docId":"demo","doc":`+doc+`,"markdown":"hi","schemaVersion":"richtext-v1"}`))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("save err=%v resp=%v", err, resp)
	}
	resp.Body.Close()
	if got, ok := p.LoadDoc(context.Background(), "demo"); !ok || got != doc {
		t.Errorf("LoadDoc=(%q, %v), want %q", got, ok, doc)
	}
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
			srv, _ := newTestServer(t, WithDevGrantAll(), WithSaveHandler(func(context.Context, SaveRequest) error { return tc.err }))
			resp, err := http.Post(srv.URL+SaveURL, "application/json", strings.NewReader(`{"docId":"demo","doc":{"type":"doc"},"markdown":"","schemaVersion":"richtext-v1"}`))
			if err != nil {
				t.Fatalf("POST: %v", err)
			}
			defer resp.Body.Close()
			var body struct{ Error string }
			_ = json.NewDecoder(resp.Body).Decode(&body)
			if resp.StatusCode != tc.status || body.Error != tc.code {
				t.Errorf("got %d %q, want %d %q", resp.StatusCode, body.Error, tc.status, tc.code)
			}
		})
	}
}

func TestUploadReturnsDataUrl(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll())
	resp, body := postUpload(t, srv.URL+UploadURL, []byte{0x89, 'P', 'N', 'G', 0x0D, 0x0A, 0x1A, 0x0A},
		map[string]string{"X-Upload-Name": "tiny.png", "X-Upload-Type": "image/png", "Content-Type": "image/png"})
	var out struct{ URL string }
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &out) != nil || !strings.HasPrefix(out.URL, "data:image/png;base64,") {
		t.Fatalf("upload status=%d body=%s", resp.StatusCode, body)
	}
}

func TestCapabilityGate(t *testing.T) {
	enforcing, granted := New(), New(WithDevGrantAll())
	req := httptest.NewRequest(http.MethodPost, SaveURL, nil).WithContext(auth.WithTokenScopes(context.Background(), []string{"posts:read"}))
	if enforcing.allow(req, "document:write") || enforcing.allow(req, "upload:images") || !granted.allow(req, "document:write") {
		t.Error("capability gate mismatch")
	}
}

func TestSaveDeniedWithoutCapability(t *testing.T) {
	p := New()
	req := httptest.NewRequest(http.MethodPost, SaveURL, strings.NewReader(`{"docId":"demo","doc":null}`)).
		WithContext(auth.WithTokenScopes(context.Background(), []string{"posts:read"}))
	rr := httptest.NewRecorder()
	p.handleSave(rr, req)
	var body struct{ Error string }
	_ = json.NewDecoder(rr.Body).Decode(&body)
	if rr.Code != http.StatusForbidden || body.Error != "E_CAPABILITY_DENIED" {
		t.Errorf("got %d %q, want 403 E_CAPABILITY_DENIED", rr.Code, body.Error)
	}
}

func TestSaveRejectsOversizeBody(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll())
	resp, err := http.Post(srv.URL+SaveURL, "application/json", strings.NewReader(`{"docId":"demo","doc":"`+strings.Repeat("A", maxSaveBytes+1024)+`"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Fatal("oversize save accepted")
	}
}

func TestUploadRejectsNonImage(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll())
	if resp, _ := postUpload(t, srv.URL+UploadURL, []byte("<script>alert(1)</script>"), map[string]string{"Content-Type": "image/png", "X-Upload-Type": "image/png"}); resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("got %d want 415", resp.StatusCode)
	}
}

func TestUploadAcceptsRealImage(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll())
	resp, body := postUpload(t, srv.URL+UploadURL, onePixelPNG, map[string]string{"X-Upload-Type": "text/html"})
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "data:image/png") {
		t.Fatalf("status=%d body=%s", resp.StatusCode, body)
	}
}

func TestReadViewGated(t *testing.T) {
	p := New()
	req := func(scope string) *http.Request {
		return httptest.NewRequest(http.MethodGet, ReadURL+"?doc=demo", nil).WithContext(auth.WithTokenScopes(context.Background(), []string{scope}))
	}
	if p.allow(req("posts:read"), "document:read") || !p.allow(req("document:read"), "document:read") {
		t.Error("read gate mismatch")
	}
}

func TestReadViewNoScriptCSP(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll())
	_, _ = http.Post(srv.URL+SaveURL, "application/json", strings.NewReader(`{"docId":"demo","doc":{"type":"doc","content":[{"type":"paragraph"}]}}`))
	resp, _ := httpGet(t, srv.URL+ReadURL+"?doc=demo")
	csp := resp.Header.Get("Content-Security-Policy")
	if strings.Contains(csp, "script-src 'self' 'unsafe-inline'") || !strings.Contains(csp, "style-src 'self' 'unsafe-inline'") {
		t.Errorf("read view CSP = %q", csp)
	}
}

func TestUploadRejectsUnstorableName(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll())
	if resp, _ := postUpload(t, srv.URL+UploadURL, onePixelPNG, map[string]string{"X-Upload-Name": "\xff.png"}); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("got %d want 400", resp.StatusCode)
	}
}

func TestSSRReadView(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll())
	doc := `{"type":"doc","content":[{"type":"heading","attrs":{"level":1},"content":[{"type":"text","text":"Read View Works"}]},{"type":"paragraph","content":[{"type":"text","text":"Hello from the server."}]}]}`
	resp, err := http.Post(srv.URL+SaveURL, "application/json", strings.NewReader(`{"docId":"demo","doc":`+doc+`,"markdown":"# Read View Works","schemaVersion":"richtext-v1"}`))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("save err=%v resp=%v", err, resp)
	}
	resp.Body.Close()
	rv, html := httpGet(t, srv.URL+ReadURL+"?doc=demo")
	if rv.StatusCode != http.StatusOK {
		t.Fatalf("read status=%d", rv.StatusCode)
	}
	for _, want := range []string{"Read View Works", "Hello from the server.", "<h1"} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q", want)
		}
	}
	for _, bad := range []string{"<script", "<iframe"} {
		if strings.Contains(html, bad) {
			t.Errorf("unexpected %q in no-JS read view", bad)
		}
	}
}
