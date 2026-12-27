package geomap

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DonaldMurillo/gofastr/battery/auth"
	"github.com/DonaldMurillo/gofastr/framework"
)

func newTestServer(t *testing.T, opts ...Option) (*httptest.Server, *Plugin) {
	t.Helper()
	p := New(opts...)
	app := framework.NewApp(framework.WithConfig(framework.AppConfig{Name: "geomap-test"}))
	app.RegisterPlugin(p)
	if err := app.InitPlugins(); err != nil {
		t.Fatalf("InitPlugins: %v", err)
	}
	srv := httptest.NewServer(app.Router())
	t.Cleanup(srv.Close)
	return srv, p
}

func httpGet(t *testing.T, url string) (*http.Response, []byte) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, body
}

func getGeocode(t *testing.T, srv *httptest.Server, q string) (int, []GeocodeResult) {
	t.Helper()
	resp, raw := httpGet(t, srv.URL+GeocodeURL+"?q="+q)
	var body struct {
		Results []GeocodeResult `json:"results"`
	}
	_ = json.Unmarshal(raw, &body)
	return resp.StatusCode, body.Results
}

func TestInitServesAssetsWithCorrectContentTypes(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithDemoPage())
	for _, c := range []struct {
		path, ct string
		want     []byte
	}{
		{MapJSURL, "text/javascript; charset=utf-8", mapJSBytes},
		{MapCSSURL, "text/css; charset=utf-8", mapCSSBytes},
	} {
		resp, body := httpGet(t, srv.URL+c.path)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != c.ct || !bytes.Equal(body, c.want) {
			t.Errorf("%s: status=%d ct=%q len=%d want %d", c.path, resp.StatusCode, resp.Header.Get("Content-Type"), len(body), len(c.want))
		}
	}
}

func TestAssetsAreNonFramed(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithDemoPage())
	for _, path := range []string{MapJSURL, MapCSSURL} {
		resp, _ := httpGet(t, srv.URL+path)
		csp := resp.Header.Get("Content-Security-Policy")
		if resp.Header.Get("Cross-Origin-Resource-Policy") == "cross-origin" ||
			strings.Contains(csp, "sandbox allow-scripts") || strings.Contains(csp, "frame-ancestors http") {
			t.Errorf("%s: unexpected framed headers: corp=%q csp=%q", path, resp.Header.Get("Cross-Origin-Resource-Policy"), csp)
		}
	}
}

func TestDemoPageHostPageCSP(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithDemoPage())
	resp, _ := httpGet(t, srv.URL+DemoURL)
	csp := resp.Header.Get("Content-Security-Policy")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("demo status=%d ct=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	for _, want := range []string{"https://tiles.openfreemap.org", "worker-src blob:", "connect-src 'self' https://tiles.openfreemap.org"} {
		if !strings.Contains(csp, want) {
			t.Errorf("demo CSP missing %q", want)
		}
	}
}

func TestDemoPageWiresRuntime(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithDemoPage())
	_, body := httpGet(t, srv.URL+DemoURL)
	page := string(body)
	for _, want := range []string{"--color-", `<link rel="stylesheet" href="` + MapCSSURL, `<script src="` + MapJSURL, `data-color-scheme="light"`, `data-fui-geomap`, `data-label="Tokyo"`, `input[name="map_doc"]`} {
		if !strings.Contains(page, want) {
			t.Errorf("demo page missing %q", want)
		}
	}
}

func TestMountRendersHostPageMarker(t *testing.T) {
	out := string(New(WithDevGrantAll(), WithStyle("positron")).Mount(MountConfig{}))
	for _, want := range []string{`data-fui-geomap`, `data-config="`, `&quot;style&quot;:&quot;positron&quot;`, `data-save-url="/__gofastr/plugin/map/save"`, `input type="hidden" name="map_doc"`} {
		if !strings.Contains(out, want) {
			t.Errorf("Mount missing %q", want)
		}
	}
	for _, bad := range []string{`data-fui-plugin="map"`, `data-fui-plugin-docid`} {
		if strings.Contains(out, bad) {
			t.Errorf("Mount must not contain %q", bad)
		}
	}
}

func TestMountConfigCarriesControlFlags(t *testing.T) {
	defaults := string(New().Mount(MountConfig{}))
	for _, want := range []string{`&quot;geolocate&quot;:true`, `&quot;scale&quot;:true`, `&quot;cluster&quot;:false`, `&quot;clusterRadius&quot;:50`, `&quot;clusterMaxZoom&quot;:14`, `&quot;searchURL&quot;:&quot;&quot;`} {
		if !strings.Contains(defaults, want) {
			t.Errorf("default Mount missing %q", want)
		}
	}
	tuned := string(New(WithoutGeolocateControl(), WithoutScaleControl(), WithClustering(), WithClusterRadius(80), WithClusterMaxZoom(9)).Mount(MountConfig{}))
	for _, want := range []string{`&quot;geolocate&quot;:false`, `&quot;scale&quot;:false`, `&quot;cluster&quot;:true`, `&quot;clusterRadius&quot;:80`, `&quot;clusterMaxZoom&quot;:9`} {
		if !strings.Contains(tuned, want) {
			t.Errorf("tuned Mount missing %q", want)
		}
	}
}

func TestSaveRoundTripDevGrant(t *testing.T) {
	srv, p := newTestServer(t, WithDevGrantAll())
	markers := []mapMarker{{ID: "m1", Lat: 40.7128, Lng: -74.006, Label: "NYC"}}
	payload, _ := json.Marshal(map[string]any{
		"docId": "demo", "doc": map[string]any{"lat": 40.7128, "lng": -74.006, "zoom": 11.0, "markers": markers},
		"lat": 40.7128, "lng": -74.006, "zoom": 11.0, "markers": markers, "schemaVersion": "map-v1",
	})
	resp, err := http.Post(srv.URL+SaveURL, "application/json", bytes.NewReader(payload))
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("POST save err=%v resp=%v", err, resp)
	}
	resp.Body.Close()
	docJSON, ok := p.LoadDoc(context.Background(), "demo")
	if !ok {
		t.Fatal("doc missing after save")
	}
	var got mapDoc
	if err := json.Unmarshal([]byte(docJSON), &got); err != nil || got.Lat != 40.7128 || got.Lng != -74.006 || got.Zoom != 11 || len(got.Markers) != 1 || got.Markers[0].ID != "m1" {
		t.Fatalf("LoadDoc mismatch: %+v err=%v", got, err)
	}
	for _, k := range []string{`"lat"`, `"lng"`, `"zoom"`, `"markers"`} {
		if !strings.Contains(docJSON, k) {
			t.Errorf("missing lowercase key %s", k)
		}
	}
	for _, k := range []string{`"Lat"`, `"Lng"`, `"Zoom"`, `"Markers"`} {
		if strings.Contains(docJSON, k) {
			t.Errorf("leaked uppercase key %s", k)
		}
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
			resp, err := http.Post(srv.URL+SaveURL, "application/json", strings.NewReader(`{"docId":"demo","doc":{"lat":1,"lng":2,"zoom":3,"markers":[]},"lat":1,"lng":2,"zoom":3,"markers":[],"schemaVersion":"map-v1"}`))
			if err != nil {
				t.Fatalf("POST: %v", err)
			}
			defer resp.Body.Close()
			var got struct{ Error string }
			_ = json.NewDecoder(resp.Body).Decode(&got)
			if resp.StatusCode != tc.status || got.Error != tc.code {
				t.Errorf("got %d %q, want %d %q", resp.StatusCode, got.Error, tc.status, tc.code)
			}
		})
	}
}

func TestCapabilityGate(t *testing.T) {
	enforcing, granted := New(), New(WithDevGrantAll())
	req := httptest.NewRequest(http.MethodPost, SaveURL, nil).WithContext(auth.WithTokenScopes(context.Background(), []string{"posts:read"}))
	if enforcing.allow(req, "document:write") || !granted.allow(req, "document:write") {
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

func TestNewRejectsBadStyleConfig(t *testing.T) {
	mustPanic := func(t *testing.T, fn func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic")
			}
		}()
		fn()
	}
	t.Run("empty style", func(t *testing.T) {
		mustPanic(t, func() { New(WithMapConfig(MapConfig{Style: "", Styles: []string{"liberty"}})) })
	})
	t.Run("empty style-switcher entry", func(t *testing.T) { mustPanic(t, func() { New(WithStyles("liberty", "")) }) })
}

func TestUIHostOption(t *testing.T) {
	if UIHostOption() == nil {
		t.Fatal("UIHostOption returned nil")
	}
}

// --- Geocode tests ---

func TestGeocodeRouteAbsentWithoutSearch(t *testing.T) {
	srv, p := newTestServer(t, WithDevGrantAll())
	if st, _ := getGeocode(t, srv, "london"); st == http.StatusOK || p.DefaultConfig().SearchURL != "" || slices.Contains(p.Capabilities(), CapGeocode) {
		t.Errorf("search leaked when disabled: status=%d url=%q caps=%v", st, p.DefaultConfig().SearchURL, p.Capabilities())
	}
}

func TestGeocodeReturnsResults(t *testing.T) {
	srv, p := newTestServer(t, WithDevGrantAll(), WithGeocoder(func(_ context.Context, q string) ([]GeocodeResult, error) {
		return []GeocodeResult{{Label: "Tokyo, Japan (" + q + ")", Lat: 35.6762, Lng: 139.6503}}, nil
	}))
	st, res := getGeocode(t, srv, "tokyo")
	if st != http.StatusOK || len(res) != 1 || res[0].Lat != 35.6762 || res[0].Lng != 139.6503 || !strings.Contains(res[0].Label, "Tokyo") || p.DefaultConfig().SearchURL != GeocodeURL {
		t.Fatalf("unexpected geocode result: st=%d res=%+v url=%q", st, res, p.DefaultConfig().SearchURL)
	}
}

func TestGeocodeRejectsEmptyQuery(t *testing.T) {
	srv, _ := newTestServer(t, WithDevGrantAll(), WithGeocoder(func(context.Context, string) ([]GeocodeResult, error) {
		t.Error("geocoder must not be called for empty query")
		return nil, nil
	}))
	if st, _ := getGeocode(t, srv, ""); st != http.StatusBadRequest {
		t.Errorf("status=%d want 400", st)
	}
}

func TestGeocodeCapabilityGate(t *testing.T) {
	var calls int32
	p := New(WithGeocoder(func(context.Context, string) ([]GeocodeResult, error) {
		atomic.AddInt32(&calls, 1)
		return nil, nil
	}))
	rr := httptest.NewRecorder()
	p.handleGeocode(rr, httptest.NewRequest(http.MethodGet, GeocodeURL+"?q=london", nil).
		WithContext(auth.WithTokenScopes(context.Background(), []string{"posts:read"})))
	if rr.Code != http.StatusForbidden || atomic.LoadInt32(&calls) != 0 {
		t.Errorf("denied: code=%d calls=%d", rr.Code, calls)
	}
	rr = httptest.NewRecorder()
	p.handleGeocode(rr, httptest.NewRequest(http.MethodGet, GeocodeURL+"?q=london", nil).
		WithContext(auth.WithTokenScopes(context.Background(), []string{CapGeocode})))
	if rr.Code != http.StatusOK {
		t.Errorf("granted: code=%d want 200", rr.Code)
	}
}

func TestGeocodeCachesResults(t *testing.T) {
	var calls int32
	srv, _ := newTestServer(t, WithDevGrantAll(), WithGeocoder(func(context.Context, string) ([]GeocodeResult, error) {
		atomic.AddInt32(&calls, 1)
		return []GeocodeResult{{Label: "London", Lat: 51.5, Lng: -0.12}}, nil
	}))
	for _, q := range []string{"london", "london", "london", "London"} {
		if st, res := getGeocode(t, srv, q); st != http.StatusOK || len(res) != 1 {
			t.Fatalf("%s: status=%d res=%d", q, st, len(res))
		}
	}
	if n := atomic.LoadInt32(&calls); n != 1 {
		t.Errorf("calls=%d want 1", n)
	}
}

func TestNominatimGeocodeParsesStringCoords(t *testing.T) {
	var gotUA, gotQ string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotUA, gotQ = r.Header.Get("User-Agent"), r.URL.Query().Get("q")
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `[{"display_name":"Reykjavík, Iceland","lat":"64.1466","lon":"-21.9426"},{"display_name":"broken","lat":"not-a-number","lon":"0"}]`)
	}))
	defer upstream.Close()
	srv, _ := newTestServer(t, WithDevGrantAll(), WithGeocodeEndpoint(upstream.URL), WithGeocodeUserAgent("geomap-test/1.0 (+https://example.test)"))
	st, res := getGeocode(t, srv, "reykjavik")
	if st != http.StatusOK || len(res) != 1 || res[0].Lat != 64.1466 || res[0].Lng != -21.9426 || gotQ != "reykjavik" || gotUA != "geomap-test/1.0 (+https://example.test)" {
		t.Fatalf("unexpected nominatim result: st=%d res=%+v q=%q ua=%q", st, res, gotQ, gotUA)
	}
}

func TestNominatimUpstreamFailureIs502(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }))
	defer upstream.Close()
	srv, _ := newTestServer(t, WithDevGrantAll(), WithGeocodeEndpoint(upstream.URL))
	if st, _ := getGeocode(t, srv, "nowhere"); st != http.StatusBadGateway {
		t.Errorf("status=%d want 502", st)
	}
}

func TestDefaultGeocodeUserAgentIsSet(t *testing.T) {
	p := New(WithSearch())
	if !strings.Contains(p.geocodeUA, Version) || p.geocodeEndpoint != defaultGeocodeEndpoint {
		t.Errorf("ua=%q endpoint=%q", p.geocodeUA, p.geocodeEndpoint)
	}
}

func TestReserveUpstreamSlotSpacesRequests(t *testing.T) {
	p := New(WithSearch())
	start := time.Now()
	if err := p.reserveUpstreamSlot(context.Background()); err != nil || time.Since(start) > 100*time.Millisecond {
		t.Fatalf("first slot err=%v elapsed=%v", err, time.Since(start))
	}
	start = time.Now()
	if err := p.reserveUpstreamSlot(context.Background()); err != nil || time.Since(start) < geocodeMinInterval-50*time.Millisecond {
		t.Fatalf("second slot err=%v elapsed=%v", err, time.Since(start))
	}
}

func TestReserveUpstreamSlotRefusesLongQueue(t *testing.T) {
	p := New(WithSearch())
	p.geoNext = time.Now().Add(geocodeMaxWait + time.Second)
	if err := p.reserveUpstreamSlot(context.Background()); err == nil {
		t.Fatal("want errGeocodeBusy")
	}
}

func TestGeocodeRateLimitedIs429(t *testing.T) {
	srv, p := newTestServer(t, WithDevGrantAll(), WithGeocodeEndpoint("http://127.0.0.1:1/never-called"))
	p.geoNext = time.Now().Add(geocodeMaxWait + time.Second)
	if st, _ := getGeocode(t, srv, "busy"); st != http.StatusTooManyRequests {
		t.Errorf("status=%d want 429", st)
	}
}
