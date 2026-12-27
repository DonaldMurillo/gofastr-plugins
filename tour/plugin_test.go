package tour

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
	opts = append([]Option{WithTour("welcome", []Step{
		{Selector: "#a", Title: "A", Body: "a body", Placement: PlacementAuto},
		{Selector: "#b", Title: "B", Body: "b body", Placement: PlacementTop},
	})}, opts...)
	p := New(opts...)
	app := framework.NewApp(framework.WithConfig(framework.AppConfig{Name: "tour-test"}))
	app.RegisterPlugin(p)
	if err := app.InitPlugins(); err != nil {
		t.Fatalf("InitPlugins: %v", err)
	}
	srv := httptest.NewServer(app.Router())
	t.Cleanup(srv.Close)
	return srv, p
}

func mustGet(t *testing.T, url string) (*http.Response, []byte) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, b
}

func TestGetTourReturnsRegisteredSteps(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll())
	resp, body := mustGet(t, srv.URL+ToursBaseURL+"/welcome")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("status=%d ct=%q body=%s", resp.StatusCode, resp.Header.Get("Content-Type"), body)
	}
	var got Tour
	if err := json.Unmarshal(body, &got); err != nil || got.ID != "welcome" || len(got.Steps) != 2 || got.Steps[0].Selector != "#a" || got.Steps[1].Placement != PlacementTop {
		t.Fatalf("unexpected tour: %+v err=%v", got, err)
	}
}

func TestActionsOptionsAndContentRoundTrip(t *testing.T) {
	steps := []Step{{
		Selector: "#buried", Title: "t", Body: "b", Placement: PlacementTop,
		Before:    []Action{{Type: "click", Selector: "#open"}, {Type: "wait", Selector: "#buried"}},
		After:     []Action{{Type: "click", Selector: "#open"}},
		HTML:      "<b>hi</b>",
		ClassName: "step-x",
	}}
	srv, _ := newTestServer(t, WithDevGrantAll(), WithTour("adv", steps), WithTourOptions("adv", TourOptions{Accent: "#7c3aed", ClassName: "tour-x"}))
	_, body := mustGet(t, srv.URL+ToursBaseURL+"/adv")
	var got Tour
	if err := json.Unmarshal(body, &got); err != nil || len(got.Steps) != 1 {
		t.Fatalf("decode: %+v err=%v", got, err)
	}
	s := got.Steps[0]
	if len(s.Before) != 2 || s.Before[0].Type != "click" || s.Before[0].Selector != "#open" ||
		len(s.After) != 1 || s.After[0].Type != "click" || s.HTML != "<b>hi</b>" || s.ClassName != "step-x" ||
		got.Options == nil || got.Options.Accent != "#7c3aed" || got.Options.ClassName != "tour-x" {
		t.Fatalf("round-trip mismatch: %+v", got)
	}
	p2 := New(WithTourOptions("z", TourOptions{Accent: "#111"}), WithTour("z", []Step{{Selector: "#a", Title: "a", Body: "b"}}))
	if tz, ok := p2.Tour("z"); !ok || tz.Options == nil || tz.Options.Accent != "#111" || len(tz.Steps) != 1 {
		t.Errorf("WithTour after WithTourOptions lost data: %+v", tz)
	}
}

func TestGetTourUnknownReturns404(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll())
	resp, raw := mustGet(t, srv.URL+ToursBaseURL+"/does-not-exist")
	var body struct{ Error string }
	_ = json.Unmarshal(raw, &body)
	if resp.StatusCode != http.StatusNotFound || body.Error != "E_NOT_FOUND" {
		t.Fatalf("got %d/%q want 404/E_NOT_FOUND", resp.StatusCode, body.Error)
	}
}

func TestSeenRoundTrip(t *testing.T) {
	srv, p := newTestServer(t, WithDevGrantAll())
	querySeen := func() bool {
		_, raw := mustGet(t, srv.URL+SeenURL+"?tourId=welcome")
		var s struct{ Seen bool }
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatalf("decode seen: %v", err)
		}
		return s.Seen
	}
	if querySeen() {
		t.Fatal("tour reported seen before marking")
	}
	resp, err := http.Post(srv.URL+SeenURL, "application/json", strings.NewReader(`{"tourId":"welcome"}`))
	if err != nil {
		t.Fatalf("POST seen: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !querySeen() {
		t.Fatalf("mark status=%d or not seen after mark", resp.StatusCode)
	}
	if ok, err := p.seen.IsSeen(context.Background(), "welcome"); err != nil || !ok {
		t.Fatalf("store.IsSeen=(%v, %v)", ok, err)
	}
}

func TestSeenDeniedWithoutCapability(t *testing.T) {
	p := New(WithTour("gated", []Step{{Selector: "#x", Title: "X", Body: "y"}}))
	req := httptest.NewRequest(http.MethodPost, SeenURL, strings.NewReader(`{"tourId":"gated"}`)).
		WithContext(auth.WithTokenScopes(context.Background(), []string{"posts:read"}))
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	p.handleMarkSeen(rr, req)
	var body struct{ Error string }
	_ = json.NewDecoder(rr.Body).Decode(&body)
	if rr.Code != http.StatusForbidden || body.Error != "E_CAPABILITY_DENIED" {
		t.Fatalf("got %d/%q want 403/E_CAPABILITY_DENIED", rr.Code, body.Error)
	}
}

func TestCapabilityGate(t *testing.T) {
	step := WithTour("g", []Step{{Selector: "#x", Title: "X", Body: "y"}})
	enforcing, granted := New(step), New(WithDevGrantAll(), step)
	deniedReq := httptest.NewRequest(http.MethodGet, ToursBaseURL+"/g", nil).WithContext(auth.WithTokenScopes(context.Background(), []string{"posts:read"}))
	if enforcing.allow(deniedReq, "tour:read") || !granted.allow(deniedReq, "tour:read") {
		t.Error("unexpected capability gate decision")
	}
}

func TestInitServesAssetsWithCorrectContentTypes(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithDemoPage())
	for _, c := range []struct{ path, wantCT string }{
		{TourJSURL, "text/javascript; charset=utf-8"},
		{TourCSSURL, "text/css; charset=utf-8"},
	} {
		resp, body := mustGet(t, srv.URL+c.path)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != c.wantCT || len(body) == 0 {
			t.Errorf("%s: status=%d ct=%q len=%d", c.path, resp.StatusCode, resp.Header.Get("Content-Type"), len(body))
		}
	}
}

func TestAssetsAreNonFramed(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithDemoPage())
	for _, path := range []string{TourJSURL, TourCSSURL} {
		resp, _ := mustGet(t, srv.URL+path)
		csp := resp.Header.Get("Content-Security-Policy")
		if resp.Header.Get("Cross-Origin-Resource-Policy") == "cross-origin" ||
			strings.Contains(csp, "sandbox allow-scripts") || strings.Contains(csp, "frame-ancestors http") {
			t.Errorf("%s: non-framed asset leaked framed headers corp=%q csp=%q", path, resp.Header.Get("Cross-Origin-Resource-Policy"), csp)
		}
	}
}

func TestDemoPageLoadsRuntime(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithDemoPage())
	resp, raw := mustGet(t, srv.URL+DemoURL)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("demo status=%d", resp.StatusCode)
	}
	page := string(raw)
	for _, want := range []string{"--color-", `<script src="` + TourJSURL, `data-color-scheme="light"`, `id="demo-title"`, `window.gofastrTour.autoRun`} {
		if !strings.Contains(page, want) {
			t.Errorf("demo page missing %q", want)
		}
	}
}

func TestEmptyTourIsRejected(t *testing.T) {
	app := framework.NewApp(framework.WithConfig(framework.AppConfig{Name: "tour-test"}))
	app.RegisterPlugin(New(WithTour("empty", nil)))
	if err := app.InitPlugins(); err == nil {
		t.Fatal("expected InitPlugins to reject a step-less tour")
	}
}

func TestUIHostOption(t *testing.T) {
	if UIHostOption() == nil {
		t.Fatal("UIHostOption returned nil")
	}
	_ = pluginhost.BrokerScriptURL
}
