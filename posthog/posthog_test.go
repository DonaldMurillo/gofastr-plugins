package posthog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/DonaldMurillo/gofastr/battery/relay"
	"github.com/DonaldMurillo/gofastr/core/handler"
	"github.com/DonaldMurillo/gofastr/framework"
)

type fakeUpstream struct {
	srv   *httptest.Server
	mu    sync.Mutex
	reqs  []string
	bytes int64
}

func newFakeUpstream(t *testing.T) *fakeUpstream {
	t.Helper()
	f := &fakeUpstream{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, _ := io.Copy(io.Discard, r.Body)
		f.mu.Lock()
		f.reqs = append(f.reqs, r.Method+" "+r.URL.RequestURI())
		f.bytes += n
		f.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeUpstream) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.reqs...)
}

func (f *fakeUpstream) received() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.bytes
}

func testConfig() Config { return Config{Key: "phc_unit00000000000000000000"} }

func bootApp(t *testing.T, cfg Config, assets, ingest string) (*Plugin, *httptest.Server) {
	t.Helper()
	p := newWithUpstreams(cfg, assets, ingest)
	app := framework.NewApp(framework.WithConfig(framework.AppConfig{Name: "ph-unit"}))
	app.RegisterPlugin(p)
	if err := app.InitPlugins(); err != nil {
		t.Fatalf("InitPlugins: %v", err)
	}
	srv := httptest.NewServer(app.Router())
	t.Cleanup(srv.Close)
	return p, srv
}

func mustPanic(t *testing.T, wantSub string) {
	t.Helper()
	r := recover()
	if r == nil || !strings.Contains(fmt.Sprint(r), wantSub) {
		t.Fatalf("panic = %v, want substring %q", r, wantSub)
	}
}

func TestNewPanicsOnEmptyKey(t *testing.T) {
	defer mustPanic(t, "posthog:")
	_ = New(Config{})
}

func TestNewPanicsOnSecretKeys(t *testing.T) {
	for _, key := range []string{"phx_personal000000000000000", "sk_server000000000000000000"} {
		t.Run(key[:3], func(t *testing.T) { defer mustPanic(t, "posthog:"); _ = New(Config{Key: key}) })
	}
	if New(Config{Key: "phc_public0000000000000000"}) == nil {
		t.Fatal("New returned nil for valid phc_ key")
	}
}

func TestNewPanicsOnBadRegion(t *testing.T) {
	for _, region := range []string{"uk", "US", "eu ", "usa"} {
		t.Run(region, func(t *testing.T) {
			defer mustPanic(t, "posthog:")
			_ = New(Config{Key: "phc_k000000000000000000000", Region: region})
		})
	}
	for _, region := range []string{"", "us", "eu"} {
		t.Run("ok/"+region, func(t *testing.T) { _ = New(Config{Key: "phc_k000000000000000000000", Region: region}) })
	}
}

func TestPersonProfilesRenderedInBoot(t *testing.T) {
	for _, v := range []string{"identified_only", "always", "never"} {
		p := New(Config{Key: "phc_k000000000000000000000", PersonProfiles: v})
		if want := `"personProfiles":"` + v + `"`; !strings.Contains(string(p.js), want) || !strings.Contains(string(p.js), "initCfg.person_profiles = CFG.personProfiles") {
			t.Errorf("PersonProfiles %q missing in bootstrap", v)
		}
	}
}

func TestPersonProfilesOmittedWhenEmpty(t *testing.T) {
	if bytes.Contains(New(testConfig()).js, []byte(`"personProfiles"`)) {
		t.Fatal("empty PersonProfiles rendered personProfiles key")
	}
}

func TestPersonProfilesPanicsOnGarbage(t *testing.T) {
	for _, v := range []string{"sometimes", "identified", "Always"} {
		t.Run(v, func(t *testing.T) {
			defer mustPanic(t, "posthog:")
			_ = New(Config{Key: "phc_k000000000000000000000", PersonProfiles: v})
		})
	}
}

func TestNameAndBase(t *testing.T) {
	p := New(testConfig())
	if p.Name() != "posthog" || p.Base() != relay.DefaultPath {
		t.Fatalf("Name=%q Base=%q", p.Name(), p.Base())
	}
	if got := New(Config{Key: "phc_k000000000000000000000", Path: "/fp"}).Base(); got != "/fp" {
		t.Fatalf("Base() = %q, want /fp", got)
	}
}

func TestBootJSServedWithETag(t *testing.T) {
	for _, mount := range []string{relay.DefaultPath, "/fp"} {
		t.Run(mount, func(t *testing.T) {
			_, srv := bootApp(t, Config{Key: "phc_k000000000000000000000", Path: mount}, "", "")
			resp, err := http.Get(srv.URL + mount + "/boot.js")
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			etag := resp.Header.Get("ETag")
			if resp.Header.Get("Content-Type") != "application/javascript; charset=utf-8" || etag == "" {
				t.Fatalf("ct=%q etag=%q", resp.Header.Get("Content-Type"), etag)
			}
			req, _ := http.NewRequest(http.MethodGet, srv.URL+mount+"/boot.js", nil)
			req.Header.Set("If-None-Match", etag)
			resp2, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			resp2.Body.Close()
			if resp2.StatusCode != http.StatusNotModified {
				t.Fatalf("revalidation = %d, want 304", resp2.StatusCode)
			}
		})
	}
}

func TestScriptURLServesImmutable(t *testing.T) {
	p, srv := bootApp(t, testConfig(), "", "")
	u := p.ScriptURL()
	if !strings.HasPrefix(u, relay.DefaultPath+"/boot.js?v=") {
		t.Fatalf("ScriptURL() = %q", u)
	}
	resp, err := http.Get(srv.URL + u)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("status=%d cc=%q", resp.StatusCode, resp.Header.Get("Cache-Control"))
	}
}

func TestWhoamiAnonymousShape(t *testing.T) {
	_, srv := bootApp(t, testConfig(), "", "")
	resp, err := http.Get(srv.URL + relay.DefaultPath + "/whoami")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.Header.Get("Content-Type") != "application/json" || resp.Header.Get("Cache-Control") != "no-store" ||
		resp.Header.Get("X-Content-Type-Options") != "nosniff" || strings.TrimSpace(string(body)) != `{"id":null}` {
		t.Fatalf("headers=%v body=%s", resp.Header, body)
	}
}

type strSeven struct{}

func (strSeven) String() string { return "7" }

func callWhoami(p *Plugin, r *http.Request) string {
	w := httptest.NewRecorder()
	p.whoami(w, r)
	return strings.TrimSpace(w.Body.String())
}

func TestWhoamiPrincipals(t *testing.T) {
	p := New(testConfig())
	for _, tc := range []struct {
		name string
		user any
		want string
	}{
		{"string", "user-123", `{"id":"user-123"}`},
		{"stringer", strSeven{}, `{"id":"7"}`},
		{"opaque", 42, `{"id":null}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			if got := callWhoami(p, req.WithContext(handler.SetUser(req.Context(), tc.user))); got != tc.want {
				t.Fatalf("whoami = %s, want %s", got, tc.want)
			}
		})
	}
	if got := callWhoami(p, httptest.NewRequest(http.MethodGet, "/", nil)); got != `{"id":null}` {
		t.Fatalf("whoami(no user) = %s", got)
	}
}

func TestWhoamiIdentifyOverride(t *testing.T) {
	p := New(Config{
		Key: "phc_k000000000000000000000",
		Identify: func(r *http.Request) (string, bool) {
			v := r.Header.Get("X-Test-User")
			return v, v != ""
		},
	})
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("X-Test-User", "from-header")
	if got := callWhoami(p, req); got != `{"id":"from-header"}` {
		t.Fatalf("whoami = %s", got)
	}
	if got := callWhoami(p, httptest.NewRequest(http.MethodGet, "/", nil)); got != `{"id":null}` {
		t.Fatalf("whoami(ok=false) = %s", got)
	}
}

func TestRelay404And405(t *testing.T) {
	up := newFakeUpstream(t)
	_, srv := bootApp(t, testConfig(), up.srv.URL, up.srv.URL)
	resp, err := http.Get(srv.URL + relay.DefaultPath + "/nope/e")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown tail = %d, want 404", resp.StatusCode)
	}
	req, _ := http.NewRequest(http.MethodDelete, srv.URL+relay.DefaultPath+"/ph/e", nil)
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusMethodNotAllowed || !strings.Contains(resp2.Header.Get("Allow"), "GET") || !strings.Contains(resp2.Header.Get("Allow"), "POST") || len(up.requests()) != 0 {
		t.Fatalf("DELETE status=%d allow=%q up=%v", resp2.StatusCode, resp2.Header.Get("Allow"), up.requests())
	}
}

func TestRelayForwardsTailsAndQuery(t *testing.T) {
	assets, ingest := newFakeUpstream(t), newFakeUpstream(t)
	_, srv := bootApp(t, testConfig(), assets.srv.URL, ingest.srv.URL)
	base := srv.URL + relay.DefaultPath
	for _, u := range []string{base + "/ph/e?ts=42", base + "/ph/batch", base + "/ph-assets/static/array.js"} {
		resp, err := http.Get(u)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: %v", u, err)
		}
		resp.Body.Close()
	}
	if got := ingest.requests(); len(got) != 2 || got[0] != "GET /e?ts=42" || got[1] != "GET /batch" {
		t.Fatalf("ingest = %v", got)
	}
	if got := assets.requests(); len(got) != 1 || got[0] != "GET /static/array.js" {
		t.Fatalf("assets = %v", got)
	}
}

func TestRegionHostsMapping(t *testing.T) {
	us, ok := regionHosts("us")
	if !ok || us != (hosts{"https://us-assets.i.posthog.com", "https://us.i.posthog.com", "https://us.posthog.com"}) {
		t.Fatalf("us = %+v %v", us, ok)
	}
	eu, ok := regionHosts("eu")
	if !ok || eu != (hosts{"https://eu-assets.i.posthog.com", "https://eu.i.posthog.com", "https://eu.posthog.com"}) {
		t.Fatalf("eu = %+v %v", eu, ok)
	}
	if _, ok := regionHosts("uk"); ok {
		t.Fatal("region uk resolved")
	}
}

func TestRegionUIHostInBootstrap(t *testing.T) {
	for _, tc := range []struct{ region, ui string }{{"us", "https://us.posthog.com"}, {"eu", "https://eu.posthog.com"}} {
		t.Run(tc.region, func(t *testing.T) {
			p := New(Config{Key: "phc_k000000000000000000000", Region: tc.region})
			if !bytes.Contains(p.js, []byte(`"uiHost":"`+tc.ui+`"`)) {
				t.Fatalf("missing ui_host %s", tc.ui)
			}
		})
	}
}

func TestBootConfigRenderedExactly(t *testing.T) {
	for _, dnt := range []bool{false, true} {
		t.Run(fmt.Sprint(dnt), func(t *testing.T) {
			p := New(Config{Key: "phc_rendered000000000000000", RespectDNT: dnt})
			want, _ := json.Marshal(bootConfig{APIKey: "phc_rendered000000000000000", Mount: relay.DefaultPath, UIHost: "https://us.posthog.com", RespectDNT: dnt})
			if !bytes.Contains(p.js, want) {
				t.Fatalf("missing config %s", want)
			}
		})
	}
}

func TestRenderedKeyStaysInert(t *testing.T) {
	evil := "phc_</script><script>alert(1)</script>"
	p := New(Config{Key: evil})
	want, _ := json.Marshal(bootConfig{APIKey: evil, Mount: relay.DefaultPath, UIHost: "https://us.posthog.com"})
	if bytes.Contains(p.js, []byte("</script>")) || !bytes.Contains(p.js, []byte(`\u003c`)) || !bytes.Contains(p.js, want) {
		t.Fatal("rendered key not safely JSON-escaped")
	}
}

func TestSessionReplayBodyCap(t *testing.T) {
	big := bytes.Repeat([]byte("x"), 9<<20)
	for _, tc := range []struct {
		name     string
		cfg      Config
		wantCode int
		wantSize int64
	}{
		{"replay", Config{Key: "phc_k000000000000000000000", SessionReplay: true}, http.StatusOK, int64(len(big))},
		{"default-413", testConfig(), http.StatusRequestEntityTooLarge, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			up := newFakeUpstream(t)
			_, srv := bootApp(t, tc.cfg, up.srv.URL, up.srv.URL)
			resp, err := http.Post(srv.URL+relay.DefaultPath+"/ph/e", "application/json", bytes.NewReader(big))
			if err != nil {
				t.Fatal(err)
			}
			resp.Body.Close()
			if resp.StatusCode != tc.wantCode || up.received() != tc.wantSize {
				t.Fatalf("status=%d recv=%d want %d/%d", resp.StatusCode, up.received(), tc.wantCode, tc.wantSize)
			}
		})
	}
}

type stubHost struct {
	got string
	err error
}

func (s *stubHost) RegisterExternalScript(src string) error { s.got = src; return s.err }

func TestAttachRegistersAndPropagates(t *testing.T) {
	p := New(testConfig())
	ok := &stubHost{}
	if err := p.Attach(ok); err != nil || ok.got != p.ScriptURL() {
		t.Fatalf("Attach = %v got=%q", err, ok.got)
	}
	boom := errors.New("boom")
	if err := p.Attach(&stubHost{err: boom}); err != boom {
		t.Fatalf("Attach err = %v", err)
	}
}

func TestSelfHostRoutesEverything(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("self:" + r.URL.Path)) }))
	t.Cleanup(up.Close)
	p, srv := bootApp(t, Config{Key: "phc_x", SelfHost: up.URL}, "", "")
	for _, tail := range []string{"/ph/e/batch", "/ph-assets/static/array.js"} {
		res, err := http.Get(srv.URL + p.Base() + tail)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != http.StatusOK || !strings.Contains(string(body), "self:") {
			t.Fatalf("%s: status=%d body=%q", tail, res.StatusCode, body)
		}
	}
	if !strings.Contains(string(p.js), up.URL) {
		t.Fatal("bootstrap missing self-host origin")
	}
}

func TestSelfHostExcludesRegion(t *testing.T) {
	defer mustPanic(t, "posthog:")
	New(Config{Key: "phc_x", SelfHost: "http://127.0.0.1:8000", Region: "eu"})
}

func TestServedBootHasNoPlaceholder(t *testing.T) {
	p := New(testConfig())
	if bytes.Contains(p.js, []byte(configPlaceholder)) || !bytes.Contains(p.js, []byte(`var CFG = {"apiKey"`)) {
		t.Fatal("served boot.js placeholder replacement failed")
	}
}

type idPrincipal struct{ id string }

func (p idPrincipal) GetID() string { return p.id }

type idAndStringer struct{ idPrincipal }

func (idAndStringer) String() string { return "display-name-not-an-id" }

func TestWhoamiGetIDPrincipals(t *testing.T) {
	p, srv := bootApp(t, testConfig(), "", "")
	for name, tc := range map[string]struct {
		user any
		want string
	}{
		"getid":             {idPrincipal{"u-42"}, `{"id":"u-42"}`},
		"getid_over_string": {idAndStringer{idPrincipal{"u-7"}}, `{"id":"u-7"}`},
	} {
		t.Run(name, func(t *testing.T) {
			req, _ := http.NewRequest(http.MethodGet, srv.URL+p.Base()+"/whoami", nil)
			if got := callWhoami(p, req.WithContext(handler.SetUser(req.Context(), tc.user))); got != tc.want {
				t.Fatalf("whoami = %s, want %s", got, tc.want)
			}
		})
	}
}
