package whiteboard

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/framework"
)

func newTestApp(t *testing.T, opts ...Option) (*framework.App, *Plugin) {
	t.Helper()
	p := New(opts...)
	app := framework.NewApp(framework.WithConfig(framework.AppConfig{Name: "whiteboard-test"}))
	app.RegisterPlugin(p)
	if err := app.InitPlugins(); err != nil {
		t.Fatalf("InitPlugins: %v", err)
	}
	return app, p
}

func newTestServer(t *testing.T, opts ...Option) *httptest.Server {
	t.Helper()
	app, _ := newTestApp(t, opts...)
	srv := httptest.NewServer(app.Router())
	t.Cleanup(srv.Close)
	return srv
}

type testHub struct {
	mu      sync.Mutex
	pidSeq  int
	history [][]byte
	subs    map[string]chan RoomEvent
	colors  map[string]string
}

func newTestHub() *testHub {
	return &testHub{subs: map[string]chan RoomEvent{}, colors: map[string]string{}}
}

func (h *testHub) Subscribe(ctx context.Context, _ string, yield func(RoomEvent) error) error {
	h.mu.Lock()
	h.pidSeq++
	pid, color := fmt.Sprintf("p-%d", h.pidSeq), fmt.Sprintf("color-%d", h.pidSeq)
	ch := make(chan RoomEvent, 16)
	h.subs[pid], h.colors[pid] = ch, color
	replay := append([][]byte{}, h.history...)
	count := len(h.subs)
	h.mu.Unlock()
	defer func() { h.mu.Lock(); delete(h.subs, pid); delete(h.colors, pid); h.mu.Unlock() }()

	if err := yield(RoomEvent{Kind: EventHello, PID: pid, Color: color, Count: count}); err != nil {
		return err
	}
	for _, u := range replay {
		if err := yield(RoomEvent{Kind: EventSync, Update: u}); err != nil {
			return err
		}
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case ev, ok := <-ch:
			if !ok {
				return nil
			}
			if err := yield(ev); err != nil {
				return err
			}
		}
	}
}

func (h *testHub) Publish(_ context.Context, _, fromPID string, ev RoomEvent) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if ev.Kind == EventSync {
		h.history = append(h.history, ev.Update)
	}
	if ev.Kind == EventPresence {
		ev.Color = h.colors[fromPID]
	}
	for pid, ch := range h.subs {
		if pid != fromPID {
			select {
			case ch <- ev:
			default:
			}
		}
	}
	return nil
}

func mustPostStatus(t *testing.T, url, body string, want int) string {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != want {
		t.Fatalf("POST %s status=%d want %d body=%q", url, resp.StatusCode, want, b)
	}
	return string(b)
}

func mustPanic(t *testing.T, msg string, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal(msg)
		}
	}()
	fn()
}

func TestNewDefaults(t *testing.T) {
	p := New()
	if got := p.Capabilities(); len(got) != 1 || got[0] != "theme:read" {
		t.Fatalf("default capabilities = %v, want [theme:read]", got)
	}
	m := p.Manifest()
	if m.Entry != BoardHTMLURL || m.Isolation != pluginhost.IsolationSandboxOpaque || strings.Join(m.Sandbox, ",") != "allow-scripts" || m.Schema != SchemaVersion {
		t.Fatalf("unexpected manifest: %+v", m)
	}
}

func TestWithRoomHubGrantsSyncRoom(t *testing.T) {
	hub := newTestHub()
	p := New(WithRoomHub(hub.Subscribe, hub.Publish))
	if !slices.Contains(p.Capabilities(), CapSyncRoom) {
		t.Fatalf("WithRoomHub must append %s, got %v", CapSyncRoom, p.Capabilities())
	}
}

func TestNewPanicsWhenSyncRoomImpliedWithoutHub(t *testing.T) {
	for _, grant := range []string{CapSyncRoom, "sync:*", "*:*"} {
		mustPanic(t, fmt.Sprintf("New(WithCapabilities(%q)) without hub must panic", grant), func() {
			_ = New(WithCapabilities(grant))
		})
	}
}

func TestNewPanicsOnHalfWiredHub(t *testing.T) {
	hub := newTestHub()
	mustPanic(t, "half-wired hub (subscribe only) must panic", func() {
		_ = New(WithRoomHub(hub.Subscribe, nil))
	})
}

func TestInitServesAssetsWithCorrectContentTypes(t *testing.T) {
	hub := newTestHub()
	srv := newTestServer(t, WithDevGrantAll(), WithDemoPage(), WithRoomHub(hub.Subscribe, hub.Publish))
	for _, c := range []struct{ path, wantCT string }{
		{BoardHTMLURL, "text/html; charset=utf-8"},
		{BoardJSURL, "text/javascript; charset=utf-8"},
		{BoardCSSURL, "text/css; charset=utf-8"},
		{AdapterScriptURL, "text/javascript; charset=utf-8"},
		{ConfigScriptURL, "text/javascript; charset=utf-8"},
	} {
		resp, err := http.Get(srv.URL + c.path)
		if err != nil {
			t.Fatalf("GET %s: %v", c.path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != c.wantCT || len(body) == 0 {
			t.Errorf("%s: status=%d ct=%q len=%d", c.path, resp.StatusCode, resp.Header.Get("Content-Type"), len(body))
		}
	}
}

func TestFramedCSPForbidsConnections(t *testing.T) {
	hub := newTestHub()
	srv := newTestServer(t, WithDevGrantAll(), WithRoomHub(hub.Subscribe, hub.Publish))
	for _, path := range []string{BoardHTMLURL, BoardJSURL, BoardCSSURL} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		resp.Body.Close()
		csp := resp.Header.Get("Content-Security-Policy")
		if !strings.Contains(csp, "connect-src 'none'") || !strings.Contains(csp, "sandbox allow-scripts") {
			t.Errorf("%s: unexpected framed CSP %q", path, csp)
		}
	}
}

func TestRoutesFailClosedWithoutHub(t *testing.T) {
	srv := newTestServer(t, WithDemoPage())
	body := `{"pid":"p-1","kind":"sync","update":"AAAA"}`
	mustPostStatus(t, srv.URL+PublishURL, body, http.StatusForbidden)
	resp2, err := http.Get(srv.URL + StreamURL)
	if err != nil {
		t.Fatalf("GET stream: %v", err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusForbidden {
		t.Fatalf("stream without hub: status=%d want 403", resp2.StatusCode)
	}

	srvDev := newTestServer(t, WithDevGrantAll())
	if b := mustPostStatus(t, srvDev.URL+PublishURL, body, http.StatusServiceUnavailable); !strings.Contains(b, "E_NO_ROOM_HUB") {
		t.Fatalf("dev-bypass denial must name E_NO_ROOM_HUB, got %q", b)
	}
}

type sseReader struct {
	sc    *bufio.Scanner
	event string
}

func newSSEReader(r io.Reader) *sseReader {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	return &sseReader{sc: sc}
}

func (sr *sseReader) wait(t *testing.T, wantEvent string, timeout time.Duration) string {
	t.Helper()
	type res struct {
		data string
		ok   bool
	}
	done := make(chan res, 1)
	go func() {
		for sr.sc.Scan() {
			line := sr.sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				sr.event = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: ") && sr.event == wantEvent:
				done <- res{strings.TrimPrefix(line, "data: "), true}
				return
			}
		}
		done <- res{}
	}()
	select {
	case r := <-done:
		if !r.ok {
			t.Fatalf("stream ended before %q", wantEvent)
		}
		return r.data
	case <-time.After(timeout):
		t.Fatalf("timed out waiting for %q SSE event", wantEvent)
		return ""
	}
}

func openStream(t *testing.T, url string) (*http.Response, *sseReader) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp, newSSEReader(resp.Body)
}

func TestRoomRoundTripReplayAndLive(t *testing.T) {
	hub := newTestHub()
	srv := newTestServer(t, WithDevGrantAll(), WithRoomHub(hub.Subscribe, hub.Publish))

	resp1, sr1 := openStream(t, srv.URL+StreamURL+"?docId=demo")
	if ct := resp1.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("stream Content-Type=%q", ct)
	}
	if h1 := sr1.wait(t, "hello", 3*time.Second); !strings.Contains(h1, `"pid":"p-1"`) || !strings.Contains(h1, `"color":"color-1"`) || !strings.Contains(h1, `"participants":1`) {
		t.Fatalf("unexpected hello1: %q", h1)
	}

	stroke := []byte{0x01, 0x02, 0x03, 0x04}
	mustPostStatus(t, srv.URL+PublishURL, fmt.Sprintf(`{"docId":"demo","pid":"p-1","kind":"sync","update":%q}`, base64.StdEncoding.EncodeToString(stroke)), http.StatusOK)

	_, sr2 := openStream(t, srv.URL+StreamURL+"?docId=demo")
	if h2 := sr2.wait(t, "hello", 3*time.Second); !strings.Contains(h2, `"pid":"p-2"`) {
		t.Fatalf("unexpected hello2: %q", h2)
	}
	if got, err := base64.StdEncoding.DecodeString(sr2.wait(t, "sync", 3*time.Second)); err != nil || string(got) != string(stroke) {
		t.Fatalf("replayed update mismatch: %q err=%v", got, err)
	}

	live := []byte{0x09, 0x08}
	mustPostStatus(t, srv.URL+PublishURL, fmt.Sprintf(`{"docId":"demo","pid":"p-2","kind":"sync","update":%q}`, base64.StdEncoding.EncodeToString(live)), http.StatusOK)
	if got, _ := base64.StdEncoding.DecodeString(sr1.wait(t, "sync", 3*time.Second)); string(got) != string(live) {
		t.Fatalf("live fan-out mismatch: %q", got)
	}

	mustPostStatus(t, srv.URL+PublishURL, `{"docId":"demo","pid":"p-2","kind":"presence","x":0.5,"y":0.25,"down":true}`, http.StatusOK)
	if pres := sr1.wait(t, "presence", 3*time.Second); !strings.Contains(pres, `"color":"color-2"`) || strings.Contains(strings.ToLower(pres), "name") {
		t.Fatalf("unexpected presence: %q", pres)
	}
}

func TestPublishEchoExclusion(t *testing.T) {
	hub := newTestHub()
	srv := newTestServer(t, WithDevGrantAll(), WithRoomHub(hub.Subscribe, hub.Publish))

	_, sr1 := openStream(t, srv.URL+StreamURL)
	sr1.wait(t, "hello", 3*time.Second)
	mustPostStatus(t, srv.URL+PublishURL, fmt.Sprintf(`{"pid":"p-1","kind":"sync","update":%q}`, base64.StdEncoding.EncodeToString([]byte{1, 2, 3})), http.StatusOK)

	_, sr2 := openStream(t, srv.URL+StreamURL)
	sr2.wait(t, "hello", 3*time.Second)
	mustPostStatus(t, srv.URL+PublishURL, fmt.Sprintf(`{"pid":"p-2","kind":"sync","update":%q}`, base64.StdEncoding.EncodeToString([]byte{9, 9, 9})), http.StatusOK)
	if got, _ := base64.StdEncoding.DecodeString(sr1.wait(t, "sync", 3*time.Second)); string(got) != "\x09\x09\x09" {
		t.Fatalf("first sync on stream 1 = %q — own publish was echoed back", got)
	}
}

func TestPublishRejectsBadPayloads(t *testing.T) {
	hub := newTestHub()
	srv := newTestServer(t, WithDevGrantAll(), WithRoomHub(hub.Subscribe, hub.Publish))
	for _, body := range []string{
		`{"pid":"p-1","kind":"chat","update":"AAAA"}`,
		`{"pid":"p-1","kind":"sync","update":"!!!not-base64!!!"}`,
		`{"kind":"sync","update":"AAAA"}`,
		`{"pid":"p-1","kind":"sync","update":""}`,
		`pid=p-1`,
	} {
		mustPostStatus(t, srv.URL+PublishURL, body, http.StatusBadRequest)
	}
}

func TestPublishCapsBodySize(t *testing.T) {
	hub := newTestHub()
	srv := newTestServer(t, WithDevGrantAll(), WithRoomHub(hub.Subscribe, hub.Publish))
	big := make([]byte, maxPublishBytes+4096)
	mustPostStatus(t, srv.URL+PublishURL, fmt.Sprintf(`{"pid":"p-1","kind":"sync","update":%q}`, base64.StdEncoding.EncodeToString(big)), http.StatusBadRequest)
}

func TestMountMarker(t *testing.T) {
	m := string(Mount(MountConfig{DocID: "room-7", MinHeight: "500px"}))
	if !strings.Contains(m, `data-fui-plugin="whiteboard"`) || !strings.Contains(m, `data-fui-plugin-docid="room-7"`) || strings.Contains(m, "allow-same-origin") {
		t.Fatalf("unexpected marker: %s", m)
	}
}

func TestMountDefaults(t *testing.T) {
	m := string(Mount(MountConfig{}))
	if !strings.Contains(m, `data-fui-plugin-docid="demo"`) || !strings.Contains(m, `data-fui-plugin-minheight="480px"`) {
		t.Fatalf("unexpected default marker: %s", m)
	}
}

func TestConfigScriptReflectsWiring(t *testing.T) {
	if !strings.Contains(string(New(WithDevGrantAll()).configScriptBytes()), "syncEnabled: false") {
		t.Fatal("unwired instance must publish syncEnabled: false")
	}
	hub := newTestHub()
	if !strings.Contains(string(New(WithDevGrantAll(), WithRoomHub(hub.Subscribe, hub.Publish)).configScriptBytes()), "syncEnabled: true") {
		t.Fatal("wired instance must publish syncEnabled: true")
	}
}
