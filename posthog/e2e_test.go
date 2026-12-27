package posthog

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DonaldMurillo/gofastr/battery/auth"
	appui "github.com/DonaldMurillo/gofastr/core-ui/app"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/ui"
	uitheme "github.com/DonaldMurillo/gofastr/framework/ui/theme"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
	_ "github.com/DonaldMurillo/gofastr/sqlite/stdlib"
	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

const e2eKey = "phc_e2e0000000000000000000"

var fixtureJS = sync.OnceValues(func() ([]byte, error) {
	return os.ReadFile(filepath.Join("testdata", "posthog-js-1.418.17.min.js"))
})

type vendorReq struct {
	Method, Path, Body string
	Query              url.Values
	Events             []vendorEvent
}

type vendorEvent struct {
	Event      string         `json:"event"`
	DistinctID string         `json:"distinct_id"`
	Properties map[string]any `json:"properties"`
}

type beaconEnvelope struct {
	APIKey string        `json:"api_key"`
	Batch  []vendorEvent `json:"batch"`
}

func gunzip(b []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(zr)
}

func decodeBeacon(body []byte, query url.Values) ([]vendorEvent, error) {
	payload := body
	if form, err := url.ParseQuery(string(body)); err == nil && form.Get("data") != "" {
		raw, err := base64.StdEncoding.DecodeString(form.Get("data"))
		if err != nil {
			return nil, fmt.Errorf("base64 data param: %w", err)
		}
		payload = raw
	}
	if query.Get("compression") == "gzip-js" || (len(payload) > 2 && payload[0] == 0x1f && payload[1] == 0x8b) {
		plain, err := gunzip(payload)
		if err != nil {
			return nil, fmt.Errorf("gunzip: %w", err)
		}
		payload = plain
	}
	var env beaconEnvelope
	if err := json.Unmarshal(payload, &env); err == nil {
		return env.Batch, nil
	}
	var events []vendorEvent
	if err := json.Unmarshal(payload, &events); err != nil {
		return nil, err
	}
	return events, nil
}

type fakeVendor struct {
	mu      sync.Mutex
	reqs    []vendorReq
	srv     *httptest.Server
	variant string
}

func newFakeVendor(t *testing.T) *fakeVendor {
	t.Helper()
	f := &fakeVendor{variant: "punchy"}
	mux := http.NewServeMux()
	mux.HandleFunc("/static/array.js", func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		js, err := fixtureJS()
		if err != nil {
			t.Errorf("fixture: %v", err)
			http.Error(w, "fixture missing", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/javascript")
		w.Write(js)
	})
	mux.HandleFunc("/array/", func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true,"config":{"supportedCompression":["gzip-js","base64"]}}`)
	})
	mux.HandleFunc("/flags/", func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		w.Header().Set("Content-Type", "application/json")
		if f.variant == "" {
			fmt.Fprint(w, `{"flags":{},"errorsWhileComputingFlags":false}`)
			return
		}
		fmt.Fprintf(w, `{"flags":{"hero-copy-test":{"key":"hero-copy-test","enabled":true,"variant":%q}},"errorsWhileComputingFlags":false,"requestId":"e2e-req-1"}`, f.variant)
	})
	ingest := func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"status":1}`)
	}
	for _, p := range []string{"/e/", "/i/v0/e/", "/i/v0/e"} {
		mux.HandleFunc(p, ingest)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		f.record(r)
		http.Error(w, "unexpected path", http.StatusNotFound)
	})
	t.Cleanup(func() {
		if t.Failed() {
			for i, q := range f.requests() {
				evs, _ := json.Marshal(q.Events)
				t.Logf("vendor[%d] %s %s query=%v events=%s", i, q.Method, q.Path, q.Query, evs)
			}
		}
	})
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeVendor) record(r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	_ = r.Body.Close()
	preview := string(body)
	if len(preview) > 2048 {
		preview = preview[:2048]
	}
	req := vendorReq{Method: r.Method, Path: r.URL.Path, Query: r.URL.Query(), Body: preview}
	if strings.HasPrefix(r.URL.Path, "/e") || strings.HasPrefix(r.URL.Path, "/i/") || strings.HasPrefix(r.URL.Path, "/flags/") {
		if events, err := decodeBeacon(body, r.URL.Query()); err == nil {
			req.Events = events
		} else {
			req.Body = fmt.Sprintf("decode error: %v; body %q", err, preview)
		}
	}
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	f.mu.Unlock()
}

func (f *fakeVendor) requests() []vendorReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]vendorReq(nil), f.reqs...)
}

func (f *fakeVendor) eventsNamed(name string) []vendorEvent {
	var out []vendorEvent
	for _, q := range f.requests() {
		for _, e := range q.Events {
			if e.Event == name {
				out = append(out, e)
			}
		}
	}
	return out
}

func (f *fakeVendor) ingestionPaths() []string {
	var out []string
	for _, q := range f.requests() {
		if strings.HasPrefix(q.Path, "/e") || strings.HasPrefix(q.Path, "/i/") {
			out = append(out, q.Path)
		}
	}
	return out
}

func (f *fakeVendor) sawPath(path string) bool {
	for _, q := range f.requests() {
		if q.Path == path {
			return true
		}
	}
	return false
}

type staticScreen struct {
	title string
	body  render.HTML
}

func (s *staticScreen) ScreenTitle(context.Context) string { return s.title }
func (s *staticScreen) Render() render.HTML                { return s.body }

const pageScriptJS = `(function () {
  'use strict';
  document.addEventListener('click', function (e) {
    var t = e.target, el = t && t.closest ? t.closest('[data-buy]') : null;
    if (el && window.posthog && window.posthog.capture) window.posthog.capture('purchase', { plan: el.getAttribute('data-buy') });
  });
  function whenPosthog(fn) { window.posthog ? fn() : setTimeout(function () { whenPosthog(fn); }, 50); }
  function exposeVariant() {
    whenPosthog(function () {
      window.posthog.onFeatureFlags(function () {
        var v = window.posthog.getFeatureFlag('hero-copy-test'), h1 = document.querySelector('h1');
        if (h1) h1.setAttribute('data-ab-variant', v === undefined || v === null ? 'off' : String(v));
      });
    });
  }
  exposeVariant();
  window.addEventListener('gofastr:navigate', exposeVariant);
})();`

type e2eApp struct {
	base string
	db   *sql.DB
}

func newE2EApp(t *testing.T, vendor *fakeVendor) *e2eApp {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "app.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	uiApp := appui.NewApp("posthog-e2e")
	uiApp.WithTheme(uitheme.Default())
	layout := appui.NewLayout("main", appui.LayoutSpec{}, func(_ context.Context, l *appui.LayoutTree) render.HTML {
		return ui.Container(ui.ContainerConfig{Width: ui.ContainerPage, Pad: ui.ContainerPadPage}, l.Primary())
	})
	uiApp.Register("/", &staticScreen{"Home", `<h1 id="hero">Ship first-party</h1><p><a href="/pricing" id="nav-pricing">Pricing</a></p>`}, layout)
	uiApp.Register("/pricing", &staticScreen{"Pricing", `<h1>Pricing</h1><button type="button" data-buy="pro" id="buy-pro">Buy Pro</button>`}, layout)
	uiApp.Register("/register", &staticScreen{"Create account", `<h1>Create account</h1><form method="post" action="/auth/register"><input type="email" name="email" id="reg-email" autocomplete="email" required><input type="password" name="password" id="reg-password" autocomplete="new-password" required><button type="submit" id="register-submit">Create account</button></form>`}, layout)
	uiApp.Register("/login", &staticScreen{"Sign in", `<h1>Sign in</h1><form method="post" action="/auth/login"><input type="email" name="email" id="login-email" autocomplete="email" required><input type="password" name="password" id="login-password" autocomplete="current-password" required><button type="submit" id="login-submit">Sign in</button></form>`}, layout)

	host := uihost.New(uiApp, uihost.WithDescription("posthog e2e"))
	app := framework.NewUIHostApp(host, framework.WithDB(db), framework.WithConfig(framework.AppConfig{Name: "posthog-e2e"}))
	p := newWithUpstreams(Config{Key: e2eKey}, vendor.srv.URL, vendor.srv.URL)
	app.RegisterPlugin(p)
	if err := host.RegisterExternalScript(p.ScriptURL()); err != nil {
		t.Fatalf("register boot script: %v", err)
	}
	js := []byte(pageScriptJS)
	app.Router().Get("/__e2e/page.js", uihost.ScriptHandler(js))
	if err := host.RegisterExternalScript(uihost.ScriptURL("/__e2e/page.js", js)); err != nil {
		t.Fatalf("register page script: %v", err)
	}
	mgr := auth.New(auth.AuthConfig{DevMode: true, UserStore: auth.NewEntityUserStore(db, "auth_users"), SessionStore: auth.NewEntitySessionStore(db, "auth_sessions")})
	mgr.Use(auth.NewCorePlugin())
	if err := mgr.Init(nil); err != nil {
		t.Fatalf("auth init: %v", err)
	}
	mgr.RegisterRoutes(app.Router())
	app.Use(auth.SessionMiddleware(mgr))
	if err := app.InitPlugins(); err != nil {
		t.Fatalf("init plugins: %v", err)
	}
	srv := httptest.NewServer(app.Router())
	t.Cleanup(srv.Close)
	return &e2eApp{base: srv.URL, db: db}
}

func waitFor(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", desc)
}

var (
	browserOnce                sync.Once
	browserRoot                context.Context
	browserErr                 error
	browserKill, allocatorKill context.CancelFunc
)

func baseChromeOpts() []chromedp.ExecAllocatorOption {
	return append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", true), chromedp.Flag("disable-gpu", true), chromedp.Flag("no-sandbox", true),
		chromedp.WSURLReadTimeout(90*time.Second), chromedp.WindowSize(1280, 800))
}

func e2eBrowserCtx(t *testing.T) context.Context {
	t.Helper()
	browserOnce.Do(func() {
		opts := append(baseChromeOpts(),
			chromedp.Flag("disable-background-timer-throttling", true),
			chromedp.Flag("disable-renderer-backgrounding", true),
			chromedp.Flag("disable-backgrounding-occluded-windows", true),
			chromedp.Flag("disable-blink-features", "AutomationControlled"),
			chromedp.UserAgent("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"))
		allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(), opts...)
		bCtx, bCancel := chromedp.NewContext(allocCtx)
		if err := chromedp.Do(bCtx); err != nil {
			browserErr = err
			bCancel()
			allocCancel()
			return
		}
		browserRoot, browserKill, allocatorKill = bCtx, bCancel, allocCancel
	})
	if browserErr != nil {
		t.Fatalf("shared browser failed: %v", browserErr)
	}
	tabCtx, tabCancel := chromedp.NewContext(browserRoot)
	t.Cleanup(tabCancel)
	ctx, cancel := context.WithTimeout(tabCtx, 60*time.Second)
	t.Cleanup(cancel)
	if _, err := chromedp.Call(ctx, page.BringToFront, cdp.Empty{}); err != nil {
		t.Fatalf("bring tab to front: %v", err)
	}
	return ctx
}

func botBrowserCtx(t *testing.T) context.Context {
	t.Helper()
	allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(), baseChromeOpts()...)
	t.Cleanup(allocCancel)
	bCtx, bCancel := chromedp.NewContext(allocCtx)
	t.Cleanup(bCancel)
	ctx, cancel := context.WithTimeout(bCtx, 60*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestMain(m *testing.M) {
	code := m.Run()
	if browserKill != nil {
		browserKill()
	}
	if allocatorKill != nil {
		allocatorKill()
	}
	os.Exit(code)
}

func e2eSetup(t *testing.T) (*fakeVendor, *e2eApp, context.Context) {
	t.Helper()
	if testing.Short() {
		t.Skip("e2e: -short")
	}
	t.Parallel()
	v := newFakeVendor(t)
	return v, newE2EApp(t, v), e2eBrowserCtx(t)
}

func navigate(t *testing.T, ctx context.Context, target string) {
	t.Helper()
	if err := chromedp.Do(ctx, chromedp.Navigate(target), chromedp.WaitReady(chromedp.CSS("body"))); err != nil {
		t.Fatalf("navigate %s: %v", target, err)
	}
}

func prop(e vendorEvent, key string) string {
	if v, ok := e.Properties[key]; ok {
		return fmt.Sprint(v)
	}
	return ""
}

func fillAndSubmit(t *testing.T, ctx context.Context, emailSel, pwSel, submitSel string) {
	t.Helper()
	if err := chromedp.Do(ctx,
		chromedp.WaitVisible(chromedp.CSS(emailSel)),
		chromedp.Click(chromedp.CSS(emailSel)), chromedp.SendKeys(chromedp.CSS(emailSel), "buyer@example.com"),
		chromedp.Click(chromedp.CSS(pwSel)), chromedp.SendKeys(chromedp.CSS(pwSel), "correct-horse-battery"),
		chromedp.Click(chromedp.CSS(submitSel)),
	); err != nil {
		t.Fatalf("submit %s: %v", submitSel, err)
	}
}

func TestDeepURLPageviewCarriesUTM(t *testing.T) {
	vendor, app, ctx := e2eSetup(t)
	navigate(t, ctx, app.base+"/pricing?utm_source=newsletter&utm_campaign=aug-launch")
	waitFor(t, "a $pageview", func() bool { return len(vendor.eventsNamed("$pageview")) > 0 })
	var got *vendorEvent
	for _, e := range vendor.eventsNamed("$pageview") {
		if strings.Contains(prop(e, "$current_url"), "utm_source=newsletter") {
			got = &e
			break
		}
	}
	if got == nil || prop(*got, "utm_source") != "newsletter" || prop(*got, "utm_campaign") != "aug-launch" {
		t.Fatalf("utm pageview = %+v (all=%+v)", got, vendor.eventsNamed("$pageview"))
	}
}

func TestAttributionSurvivesSPAToPurchase(t *testing.T) {
	vendor, app, ctx := e2eSetup(t)
	navigate(t, ctx, app.base+"/?utm_source=twitter&utm_campaign=launch-week&gclid=G123")
	waitFor(t, "initial $pageview", func() bool { return len(vendor.eventsNamed("$pageview")) > 0 })
	if err := chromedp.Do(ctx, chromedp.Click(chromedp.CSS("#nav-pricing")), chromedp.WaitVisible(chromedp.CSS("#buy-pro"))); err != nil {
		t.Fatalf("SPA nav: %v", err)
	}
	if p, err := chromedp.Run(ctx, chromedp.Evaluate[string](`location.pathname + location.search`)); err != nil || strings.Contains(p, "utm_source") || strings.Contains(p, "gclid") {
		t.Fatalf("precondition path=%q err=%v", p, err)
	}
	if err := chromedp.Do(ctx, chromedp.Click(chromedp.CSS("#buy-pro"))); err != nil {
		t.Fatalf("click buy: %v", err)
	}
	waitFor(t, "purchase event", func() bool { return len(vendor.eventsNamed("purchase")) > 0 })
	p := vendor.eventsNamed("purchase")[0]
	if prop(p, "utm_source") != "twitter" || prop(p, "gclid") != "G123" || prop(p, "utm_campaign") != "launch-week" || prop(p, "plan") != "pro" {
		t.Errorf("purchase properties = %+v", p.Properties)
	}
}

func TestRealAuthIdentifyMerge(t *testing.T) {
	vendor, app, ctx := e2eSetup(t)
	atHome := func() bool {
		p, err := chromedp.Run(ctx, chromedp.Evaluate[string](`location.pathname`))
		return err == nil && p == "/"
	}
	navigate(t, ctx, app.base+"/register")
	fillAndSubmit(t, ctx, "#reg-email", "#reg-password", "#register-submit")
	waitFor(t, "redirect to / after register", atHome)

	var userID string
	waitFor(t, "auth_users row", func() bool {
		_ = app.db.QueryRow(`SELECT id FROM auth_users WHERE email = ?`, "buyer@example.com").Scan(&userID)
		return userID != ""
	})
	if n := len(vendor.eventsNamed("$identify")); n != 0 {
		t.Fatalf("%d $identify events before sign-in", n)
	}

	navigate(t, ctx, app.base+"/login")
	fillAndSubmit(t, ctx, "#login-email", "#login-password", "#login-submit")
	waitFor(t, "redirect to / after sign-in", atHome)
	waitFor(t, "$identify event", func() bool { return len(vendor.eventsNamed("$identify")) > 0 })
	id := vendor.eventsNamed("$identify")[0]
	if prop(id, "distinct_id") != userID || prop(id, "$anon_distinct_id") == "" {
		t.Errorf("$identify properties = %+v, want distinct_id=%q and $anon_distinct_id", id.Properties, userID)
	}
}

func TestBotAutomationCapturesDropped(t *testing.T) {
	if testing.Short() {
		t.Skip("e2e: -short")
	}
	t.Parallel()
	vendor := newFakeVendor(t)
	app, ctx := newE2EApp(t, vendor), botBrowserCtx(t)
	if webdriver, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`navigator.webdriver`)); err != nil || !webdriver {
		t.Fatalf("webdriver=%v err=%v", webdriver, err)
	}
	navigate(t, ctx, app.base+"/")
	waitFor(t, "SDK fetch", func() bool { return vendor.sawPath("/static/array.js") })
	if err := chromedp.Do(ctx, chromedp.Sleep(8*time.Second)); err != nil {
		t.Fatal(err)
	}
	if len(vendor.ingestionPaths()) > 0 || len(vendor.eventsNamed("$pageview")) != 0 {
		t.Errorf("bot browser sent beacons: paths=%v pageviews=%d", vendor.ingestionPaths(), len(vendor.eventsNamed("$pageview")))
	}
}

func TestFlagVariantExposureThroughRelay(t *testing.T) {
	vendor, app, ctx := e2eSetup(t)
	navigate(t, ctx, app.base+"/")
	if err := chromedp.Do(ctx, chromedp.WaitVisible(chromedp.CSS(`h1[data-ab-variant="punchy"]`))); err != nil {
		t.Fatalf("variant not applied: %v", err)
	}
	waitFor(t, "$feature_flag_called", func() bool { return len(vendor.eventsNamed("$feature_flag_called")) > 0 })
	exp := vendor.eventsNamed("$feature_flag_called")[0]
	if prop(exp, "$feature_flag_response") != "punchy" || prop(exp, "$feature_flag") != "hero-copy-test" {
		t.Errorf("exposure = %+v", exp.Properties)
	}
}

func TestIngestPathsArriveVerbatim(t *testing.T) {
	vendor, app, ctx := e2eSetup(t)
	navigate(t, ctx, app.base+"/")
	waitFor(t, "a $pageview", func() bool { return len(vendor.eventsNamed("$pageview")) > 0 })
	slashForms := 0
	for _, p := range vendor.ingestionPaths() {
		switch p {
		case "/e/", "/i/v0/e/":
			slashForms++
		case "/e", "/i/v0/e":
			t.Errorf("ingestion path %q lost trailing slash", p)
		}
	}
	if slashForms == 0 {
		t.Errorf("no trailing-slash ingestion path among %v", vendor.ingestionPaths())
	}
}
