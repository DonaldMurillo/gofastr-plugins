package logstream

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/battery/auth"
	"github.com/DonaldMurillo/gofastr/framework"
)

func testLine(n uint64) string {
	return fmt.Sprintf("12:00:%02d \x1b[32mINFO\x1b[0m svc-%d deterministic line seq=%06d", n%60, n%4, n)
}

func testSource(first, last uint64) SourceFunc {
	return func(ctx context.Context, after uint64, yield func(Line) error) error {
		for n := first; n <= last; n++ {
			if n <= after {
				continue
			}
			if err := yield(Line{Seq: n, Text: testLine(n)}); err != nil {
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		return nil
	}
}

func newTestServer(t *testing.T, opts ...Option) (*httptest.Server, *Plugin) {
	t.Helper()
	p := New(opts...)
	app := framework.NewApp(framework.WithConfig(framework.AppConfig{Name: "logstream-test"}))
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
	return newTestServer(t, WithDevGrantAll(), WithDemoPage(), WithSource(testSource(1, 50)), WithDemoControlURL("/demo/logstream/rate"))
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

func readStreamLines(t *testing.T, r io.Reader) []Line {
	t.Helper()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 64*1024)
	var out []Line
	for sc.Scan() {
		rec := sc.Bytes()
		if len(strings.TrimSpace(string(rec))) == 0 {
			t.Fatalf("blank record inside stream: %q", rec)
		}
		var l Line
		if err := json.Unmarshal(rec, &l); err != nil {
			t.Fatalf("bad record: %v (%q)", err, rec)
		}
		out = append(out, l)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan: %v", err)
	}
	return out
}

func TestInitServesAssetsWithCorrectContentTypes(t *testing.T) {
	srv, _ := fullTestServer(t)
	for _, c := range []struct{ path, wantCT string }{
		{TermHTMLURL, "text/html; charset=utf-8"},
		{TermJSURL, "text/javascript; charset=utf-8"},
		{TermCSSURL, "text/css; charset=utf-8"},
		{AdapterScriptURL, "text/javascript; charset=utf-8"},
	} {
		resp, body := mustGet(t, srv.URL+c.path)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != c.wantCT {
			t.Errorf("%s: status=%d ct=%q want %q body=%s", c.path, resp.StatusCode, resp.Header.Get("Content-Type"), c.wantCT, body)
		}
	}
}

func TestFramedAssetsCarryHeaderRelaxation(t *testing.T) {
	srv, _ := fullTestServer(t)
	for _, path := range []string{TermHTMLURL, TermJSURL, TermCSSURL} {
		resp, _ := mustGet(t, srv.URL+path)
		csp := resp.Header.Get("Content-Security-Policy")
		if resp.StatusCode != http.StatusOK || !strings.Contains(csp, "connect-src 'none'") || !strings.Contains(csp, "sandbox allow-scripts") || resp.Header.Get("Cross-Origin-Resource-Policy") == "" {
			t.Errorf("%s: status=%d csp=%q corp=%q", path, resp.StatusCode, csp, resp.Header.Get("Cross-Origin-Resource-Policy"))
		}
	}
}

func TestDemoPageContainsMountAndBroker(t *testing.T) {
	srv, _ := fullTestServer(t)
	_, page := mustGet(t, srv.URL+DemoURL)
	for _, want := range []string{`data-fui-plugin="logstream"`, pluginhost.BrokerScriptURL, AdapterScriptURL, `id="ls-live-dropped"`, `id="ls-btn-pause"`, `id="ls-btn-fast"`, "/demo/logstream/rate"} {
		if !strings.Contains(page, want) {
			t.Errorf("demo page missing %q", want)
		}
	}
}

func TestDemoPageWithoutControlURLOmitsRateSwitch(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithDemoPage(), WithSource(testSource(1, 5)))
	_, page := mustGet(t, srv.URL+DemoURL)
	if strings.Contains(page, `id="ls-btn-fast"`) || !strings.Contains(page, `id="ls-btn-pause"`) {
		t.Error("unexpected demo rate switch / pause button presence")
	}
}

func TestStreamEmitsNDJSONLines(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithSource(testSource(1, 10)))
	resp, err := http.Get(srv.URL + StreamURL)
	if err != nil {
		t.Fatalf("GET stream: %v", err)
	}
	defer resp.Body.Close()
	if resp.Header.Get("Content-Type") != "application/x-ndjson; charset=utf-8" ||
		resp.Header.Get("Cache-Control") != "no-store" ||
		resp.Header.Get("X-Accel-Buffering") != "no" {
		t.Errorf("unexpected stream headers: %v", resp.Header)
	}
	got := readStreamLines(t, resp.Body)
	if len(got) != 10 {
		t.Fatalf("got %d lines, want 10", len(got))
	}
	for i, l := range got {
		if l.Seq != uint64(i+1) || l.Text != testLine(l.Seq) || !strings.Contains(l.Text, "\x1b[32m") {
			t.Errorf("line %d mismatch: %+v", i, l)
		}
	}
}

func TestStreamAfterResumesFromSeq(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithSource(testSource(1, 10)))
	resp, err := http.Get(srv.URL + StreamURL + "?after=7")
	if err != nil {
		t.Fatalf("GET stream: %v", err)
	}
	lines := readStreamLines(t, resp.Body)
	resp.Body.Close()
	if len(lines) != 3 || lines[0].Seq != 8 || lines[2].Seq != 10 {
		t.Errorf("after=7 replay = %+v, want seqs 8..10", lines)
	}
	if bad, _ := mustGet(t, srv.URL+StreamURL+"?after=-3"); bad.StatusCode != http.StatusBadRequest {
		t.Errorf("after=-3 status=%d, want 400", bad.StatusCode)
	}
}

func TestStreamSanitizesNewlinesAndCapsLength(t *testing.T) {
	src := SourceFunc(func(_ context.Context, _ uint64, yield func(Line) error) error {
		_ = yield(Line{Seq: 1, Text: "before\r\nafter\rmiddle\nend"})
		_ = yield(Line{Seq: 2, Text: strings.Repeat("x", maxLineBytes+100)})
		return nil
	})
	srv, _ := newTestServer(t, WithDevGrantAll(), WithSource(src))
	resp, err := http.Get(srv.URL + StreamURL)
	if err != nil {
		t.Fatalf("GET stream: %v", err)
	}
	lines := readStreamLines(t, resp.Body)
	resp.Body.Close()
	if len(lines) != 2 || strings.ContainsAny(lines[0].Text, "\r\n") || !strings.Contains(lines[0].Text, "before after middle end") || len(lines[1].Text) != maxLineBytes {
		t.Fatalf("unexpected sanitized lines: %+v", lines)
	}
}

func TestCapabilityGate(t *testing.T) {
	src := testSource(1, 5)
	enforcing, granted := New(WithSource(src)), New(WithDevGrantAll(), WithSource(src))
	reqWith := func(scopes ...string) *http.Request {
		return httptest.NewRequest(http.MethodGet, StreamURL, nil).WithContext(auth.WithTokenScopes(context.Background(), scopes))
	}
	deniedReq := reqWith("posts:read")
	if enforcing.allow(deniedReq, CapStreamRead) || !enforcing.allow(reqWith("stream:read"), CapStreamRead) ||
		!enforcing.allow(reqWith("stream:*"), CapStreamRead) || !granted.allow(deniedReq, CapStreamRead) {
		t.Error("unexpected capability gate decision")
	}
}

func TestStreamDeniedWithoutCapability(t *testing.T) {
	yielded := false
	srv, _ := newTestServer(t, WithSource(func(_ context.Context, _ uint64, yield func(Line) error) error {
		yielded = true
		_ = yield(Line{Seq: 1, Text: "should never cross"})
		return nil
	}))
	req := httptest.NewRequest(http.MethodGet, StreamURL, nil).WithContext(auth.WithTokenScopes(context.Background(), []string{"posts:read"}))
	rec := httptest.NewRecorder()
	srv.Config.Handler.ServeHTTP(rec, req)
	var body struct{ Error, Capability string }
	_ = json.NewDecoder(rec.Body).Decode(&body)
	if rec.Code != http.StatusForbidden || body.Error != "E_CAPABILITY_DENIED" || body.Capability != CapStreamRead || yielded {
		t.Fatalf("status=%d body=%+v yielded=%v", rec.Code, body, yielded)
	}
}

func TestStreamStopsWhenClientDisconnects(t *testing.T) {
	release := make(chan struct{})
	srv, _ := newTestServer(t, WithDevGrantAll(), WithSource(func(ctx context.Context, _ uint64, yield func(Line) error) error {
		defer close(release)
		for n := uint64(1); ; n++ {
			if err := yield(Line{Seq: n, Text: testLine(n)}); err != nil {
				return err
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
	}))
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+StreamURL, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET stream: %v", err)
	}
	if line, err := bufio.NewReader(resp.Body).ReadString('\n'); err != nil || line == "" {
		t.Fatalf("first record missing: %q err=%v", line, err)
	}
	cancel()
	resp.Body.Close()
	select {
	case <-release:
	case <-time.After(5 * time.Second):
		t.Fatal("source was not released after client disconnect")
	}
}

func TestNewPanicsWithoutSource(t *testing.T) {
	defer func() {
		if msg, _ := recover().(string); !strings.Contains(msg, "WithSource") {
			t.Fatalf("expected panic naming WithSource, got %q", msg)
		}
	}()
	New()
}

func TestManifestInvariants(t *testing.T) {
	_, p := fullTestServer(t)
	m := p.Manifest()
	if m.Isolation != pluginhost.IsolationSandboxOpaque || m.SandboxString() != "allow-scripts" || m.Schema != SchemaVersion || m.Entry != TermHTMLURL {
		t.Fatalf("unexpected manifest: %+v", m)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}
