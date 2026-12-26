package calendar

import (
	"context"
	"encoding/json"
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

func nyEvent(id, start, end string, r *RRule) Event {
	return Event{ID: id, Title: id, Start: start, End: end, Zone: "America/New_York", RRule: r}
}

func dstEvents() []Event {
	return []Event{
		nyEvent("gapend", "2026-03-08T01:30", "2026-03-08T02:00", nil),
		nyEvent("standup", "2026-03-02T09:00", "2026-03-02T09:30", &RRule{Freq: "WEEKLY", ByDay: []string{"MO", "TU", "WE", "TH", "FR"}, Until: "2026-03-13"}),
		nyEvent("board", "2026-03-11T13:00", "2026-03-11T15:00", nil),
		nyEvent("one2one", "2026-03-11T14:30", "2026-03-11T15:30", nil),
		{ID: "offsite", Title: "Offsite", Start: "2026-03-12", End: "2026-03-14", AllDay: true, Zone: "America/New_York"},
		nyEvent("deploy", "2026-03-07T23:30", "2026-03-08T00:30", nil),
	}
}

func newTestApp(t *testing.T, opts ...Option) (*framework.App, *Plugin) {
	t.Helper()
	p := New(append([]Option{WithEventsSource(func(context.Context) ([]Event, error) { return dstEvents(), nil })}, opts...)...)
	app := framework.NewApp(framework.WithConfig(framework.AppConfig{Name: "calendar-test"}))
	app.RegisterPlugin(p)
	if err := app.InitPlugins(); err != nil {
		t.Fatalf("InitPlugins: %v", err)
	}
	return app, p
}

func fullTestServer(t *testing.T, opts ...Option) (*httptest.Server, *Plugin) {
	t.Helper()
	if len(opts) == 0 {
		opts = []Option{WithDevGrantAll(), WithDemoPage()}
	}
	app, p := newTestApp(t, opts...)
	srv := httptest.NewServer(app.Router())
	t.Cleanup(srv.Close)
	return srv, p
}

func doReq(t *testing.T, resp *http.Response, err error, label string) (*http.Response, string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", label, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(raw)
}

func getURL(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Get(url)
	return doReq(t, resp, err, "GET "+url)
}

func postRaw(t *testing.T, url, body string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Post(url, "application/json", strings.NewReader(body))
	return doReq(t, resp, err, "POST "+url)
}

func postJSON(t *testing.T, url string, body any) (*http.Response, string) {
	t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return postRaw(t, url, string(payload))
}

func mustDate(t *testing.T, s string) wall {
	t.Helper()
	w, err := parseWallDate(s)
	if err != nil {
		t.Fatalf("date %q: %v", s, err)
	}
	return w
}

func mustZone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := loadZone(name)
	if err != nil {
		t.Fatalf("loadZone(%q): %v", name, err)
	}
	return loc
}

func windowOf(t *testing.T, events []Event, from, to string, overrides map[overrideKey]Override) *occurrenceWindow {
	t.Helper()
	if overrides == nil {
		overrides = map[overrideKey]Override{}
	}
	win, err := buildOccurrences(events, overrides, mustDate(t, from), mustDate(t, to))
	if err != nil {
		t.Fatalf("buildOccurrences: %v", err)
	}
	return win
}

func findOcc(t *testing.T, win *occurrenceWindow, id string) *Occurrence {
	t.Helper()
	for i := range win.Occurrences {
		if win.Occurrences[i].ID == id {
			return &win.Occurrences[i]
		}
	}
	t.Fatalf("%s missing from window: %+v", id, win.Occurrences)
	return nil
}

func durationMinutes(t *testing.T, startUTC, endUTC string) int {
	t.Helper()
	s, err := time.Parse(time.RFC3339, startUTC)
	if err != nil {
		t.Fatalf("start %q: %v", startUTC, err)
	}
	e, err := time.Parse(time.RFC3339, endUTC)
	if err != nil {
		t.Fatalf("end %q: %v", endUTC, err)
	}
	return int(e.Sub(s).Minutes())
}

func moveReq(eventID, date string, dd, dm int) MoveRequest {
	return MoveRequest{DocID: "demo", EventID: eventID, Date: date, DayDelta: dd, MinuteDelta: dm}
}

func mustMove(t *testing.T, ev Event, ov map[overrideKey]Override, req MoveRequest, events []Event) *MoveResult {
	t.Helper()
	res, err := applyMove(ev, ov, req, events)
	if err != nil {
		t.Fatalf("applyMove: %v", err)
	}
	return res
}

func assertSeries(t *testing.T, start, end string, r *RRule, horizon, want string) {
	t.Helper()
	var out []string
	if _, err := enumSeries(nyEvent("s", start, end, r), mustDate(t, horizon), func(w wall) bool {
		out = append(out, w.String())
		return true
	}); err != nil {
		t.Fatalf("enumSeries: %v", err)
	}
	if got := strings.Join(out, " "); got != want {
		t.Fatalf("series = %s, want %s", got, want)
	}
}

func assertResolve(t *testing.T, wallStr, zone string, wantRes resolution, wantUTC string) time.Time {
	t.Helper()
	loc := mustZone(t, zone)
	w, err := parseWall(wallStr)
	if err != nil {
		t.Fatalf("parseWall(%q): %v", wallStr, err)
	}
	got, res := resolveWall(w, loc)
	if res != wantRes {
		t.Fatalf("resolveWall(%q, %s) res=%q want %q", wallStr, zone, res, wantRes)
	}
	if got.Format(time.RFC3339) != wantUTC {
		t.Fatalf("resolveWall(%q, %s) = %s want %s", wallStr, zone, got.Format(time.RFC3339), wantUTC)
	}
	return got
}

// --- Plugin construction, assets, routes, and capability gate ---

func TestNewPanicsWithoutEventsSource(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Errorf("New without WithEventsSource did not panic")
		}
	}()
	New()
}

func TestManifestIsolationInvariants(t *testing.T) {
	_, p := newTestApp(t)
	m := p.Manifest()
	if m.Entry != AppHTMLURL || m.Isolation != pluginhost.IsolationSandboxOpaque {
		t.Errorf("manifest entry/isolation = %s/%s", m.Entry, m.Isolation)
	}
	if err := m.Validate(); err != nil {
		t.Errorf("manifest.Validate: %v", err)
	}
	for _, tok := range m.Sandbox {
		if tok == "allow-same-origin" {
			t.Errorf("sandbox carries allow-same-origin")
		}
	}
}

func TestInitServesAssetsWithCorrectContentTypes(t *testing.T) {
	srv, _ := fullTestServer(t)
	for _, c := range []struct{ path, wantCT string }{
		{AppHTMLURL, "text/html; charset=utf-8"},
		{AppJSURL, "text/javascript; charset=utf-8"},
		{AppCSSURL, "text/css; charset=utf-8"},
		{AdapterScriptURL, "text/javascript; charset=utf-8"},
	} {
		resp, body := getURL(t, srv.URL+c.path)
		if resp.Header.Get("Content-Type") != c.wantCT || resp.StatusCode != http.StatusOK {
			t.Errorf("%s: status=%d ct=%q want 200 %q body=%s", c.path, resp.StatusCode, resp.Header.Get("Content-Type"), c.wantCT, body)
		}
	}
}

func TestFramedAssetsCarryHeaderRelaxation(t *testing.T) {
	srv, _ := fullTestServer(t)
	for _, path := range []string{AppHTMLURL, AppJSURL, AppCSSURL} {
		resp, _ := getURL(t, srv.URL+path)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: status=%d", path, resp.StatusCode)
		}
		csp := resp.Header.Get("Content-Security-Policy")
		if !strings.Contains(csp, "connect-src 'none'") || !strings.Contains(csp, "sandbox allow-scripts") || resp.Header.Get("Cross-Origin-Resource-Policy") == "" {
			t.Errorf("%s: bad headers csp=%q corp=%q", path, csp, resp.Header.Get("Cross-Origin-Resource-Policy"))
		}
	}
}

func TestDemoPageContainsMountAndBroker(t *testing.T) {
	srv, _ := fullTestServer(t)
	_, page := getURL(t, srv.URL+DemoURL)
	for _, want := range []string{
		`data-fui-plugin="calendar"`, pluginhost.BrokerScriptURL, AdapterScriptURL,
		`data-jump="2026-03-08"`, `data-jump="2026-11-01"`, `id="cal-req"`, `id="cal-wall"`, `id="cal-elapsed"`, `sandbox="allow-scripts"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("demo page missing %q", want)
		}
	}
}

func TestMountPublishesFieldName(t *testing.T) {
	html := string(Mount(MountConfig{DocID: "team", Field: "team_view", Doc: `{"view":{"date":"2026-03-08","mode":"week"}}`}))
	for _, want := range []string{`data-fui-plugin-field="team_view"`, `name="team_view"`} {
		if !strings.Contains(html, want) {
			t.Errorf("Mount(custom) missing %q", want)
		}
	}
	if def := string(Mount(MountConfig{DocID: "team"})); !strings.Contains(def, `data-fui-plugin-field="calendar_doc"`) {
		t.Errorf("Mount(default) missing default field: %s", def)
	}
}

func TestOccurrencesRoundTrip(t *testing.T) {
	srv, _ := fullTestServer(t)
	resp, raw := postJSON(t, srv.URL+OccurrencesURL, map[string]any{"docId": "demo", "from": "2026-03-02", "to": "2026-03-15"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("occurrences status=%d body=%s", resp.StatusCode, raw)
	}
	var win occurrenceWindow
	if err := json.Unmarshal([]byte(raw), &win); err != nil {
		t.Fatalf("decode: %v", err)
	}
	gap := findOcc(t, &win, "gapend/2026-03-08")
	if gap.EndWall != "2026-03-08T03:00" || gap.StartUTC != "2026-03-08T06:30:00Z" || !strings.Contains(gap.DSTNote, "does not exist") {
		t.Errorf("gapend = %+v", gap)
	}
	if len(win.Transitions) != 1 || win.Transitions[0].Date != "2026-03-08" {
		t.Errorf("transitions = %+v", win.Transitions)
	}
	if strings.Contains(raw, `"rrule"`) || strings.Contains(raw, `"freq"`) {
		t.Errorf("payload leaks recurrence rules: %s", raw)
	}
}

func TestOccurrencesRangeCaps(t *testing.T) {
	srv, _ := fullTestServer(t)
	for _, c := range []struct {
		name, from, to, wantCode string
		wantStatus               int
	}{
		{"to before from", "2026-03-10", "2026-03-01", "E_BAD_RANGE", http.StatusBadRequest},
		{"bad date", "03/01/2026", "2026-03-31", "E_BAD_RANGE", http.StatusBadRequest},
		{"window too large", "2025-01-01", "2026-12-31", "E_RANGE_TOO_LARGE", http.StatusBadRequest},
	} {
		resp, raw := postJSON(t, srv.URL+OccurrencesURL, map[string]any{"docId": "demo", "from": c.from, "to": c.to})
		if resp.StatusCode != c.wantStatus || !strings.Contains(raw, c.wantCode) {
			t.Errorf("%s: status=%d body=%s, want %d %s", c.name, resp.StatusCode, raw, c.wantStatus, c.wantCode)
		}
	}
}

func TestOccurrencesFailsClosedOnBadSource(t *testing.T) {
	srv, _ := fullTestServer(t, WithDevGrantAll(), WithEventsSource(func(context.Context) ([]Event, error) {
		return nil, context.DeadlineExceeded
	}))
	resp, raw := postJSON(t, srv.URL+OccurrencesURL, map[string]any{"docId": "demo", "from": "2026-03-02", "to": "2026-03-15"})
	if resp.StatusCode != http.StatusInternalServerError || !strings.Contains(raw, "E_SOURCE") {
		t.Errorf("source error: status=%d body=%s", resp.StatusCode, raw)
	}
}

func TestMoveRouteSpringForwardRoundTrip(t *testing.T) {
	srv, p := fullTestServer(t)
	resp, raw := postJSON(t, srv.URL+MoveURL, map[string]any{"docId": "demo", "eventId": "gapend", "date": "2026-03-08", "dayDelta": 0, "minuteDelta": 60})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("move status=%d body=%s", resp.StatusCode, raw)
	}
	var res MoveResult
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if res.RequestedWallMinutes != 60 || res.ActualWallMinutes != 120 || res.ElapsedMinutes != 60 || res.Occurrence.StartWall != "2026-03-08T03:30" || !strings.Contains(res.Note, "does not exist") {
		t.Errorf("move result = %+v", res)
	}
	resp, raw = postJSON(t, srv.URL+OccurrencesURL, map[string]any{"docId": "demo", "from": "2026-03-07", "to": "2026-03-09"})
	if resp.StatusCode != http.StatusOK || !strings.Contains(raw, `"startWall":"2026-03-08T03:30"`) || len(p.Overrides()) != 1 {
		t.Errorf("after move: status=%d overrides=%d raw=%s", resp.StatusCode, len(p.Overrides()), raw)
	}
}

func TestMoveRouteValidation(t *testing.T) {
	srv, _ := fullTestServer(t)
	for _, c := range []struct {
		name       string
		body       map[string]any
		wantStatus int
		wantCode   string
	}{
		{"missing event", map[string]any{"docId": "demo", "eventId": "", "date": "2026-03-08", "dayDelta": 0, "minuteDelta": 30}, http.StatusBadRequest, "E_BAD_MOVE"},
		{"unknown event", map[string]any{"docId": "demo", "eventId": "nope", "date": "2026-03-08", "dayDelta": 0, "minuteDelta": 30}, http.StatusNotFound, "E_NO_EVENT"},
		{"bad date", map[string]any{"docId": "demo", "eventId": "gapend", "date": "yesterday", "dayDelta": 0, "minuteDelta": 30}, http.StatusBadRequest, "E_BAD_MOVE"},
		{"day out of range", map[string]any{"docId": "demo", "eventId": "gapend", "date": "2026-03-08", "dayDelta": 400, "minuteDelta": 0}, http.StatusBadRequest, "E_DELTA_OUT_OF_RANGE"},
		{"minutes out of range", map[string]any{"docId": "demo", "eventId": "gapend", "date": "2026-03-08", "dayDelta": 0, "minuteDelta": 1500}, http.StatusBadRequest, "E_DELTA_OUT_OF_RANGE"},
		{"all-day with minutes", map[string]any{"docId": "demo", "eventId": "offsite", "date": "2026-03-12", "dayDelta": 0, "minuteDelta": 30}, http.StatusUnprocessableEntity, "E_BAD_MOVE"},
		{"nonexistent occurrence", map[string]any{"docId": "demo", "eventId": "board", "date": "2026-03-20", "dayDelta": 0, "minuteDelta": 30}, http.StatusUnprocessableEntity, "E_BAD_MOVE"},
	} {
		resp, raw := postJSON(t, srv.URL+MoveURL, c.body)
		if resp.StatusCode != c.wantStatus || !strings.Contains(raw, c.wantCode) {
			t.Errorf("%s: status=%d body=%s, want %d %s", c.name, resp.StatusCode, raw, c.wantStatus, c.wantCode)
		}
	}
}

func TestSavePersistsNormalizedDoc(t *testing.T) {
	srv, p := fullTestServer(t)
	resp, raw := postJSON(t, srv.URL+SaveURL, map[string]any{
		"docId": "demo", "doc": `{"schemaVersion":"calendar-v1","view":{"date":"2026-11-01","mode":"day"}}`,
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(raw, `"ok":true`) {
		t.Fatalf("save status=%d body=%s", resp.StatusCode, raw)
	}
	if got, ok := p.LoadDoc(context.Background(), "demo"); !ok || !strings.Contains(got, `"mode":"day"`) || !strings.Contains(got, `"date":"2026-11-01"`) {
		t.Fatalf("LoadDoc = %q ok=%v", got, ok)
	}
	for _, bad := range []string{
		`{"schemaVersion":"calendar-v1","view":{"date":"2026-11-01","mode":"year"}}`,
		`{"schemaVersion":"calendar-v1","view":{"date":"not-a-date","mode":"week"}}`,
		`{"schemaVersion":"datavis-v1","view":{"date":"2026-11-01","mode":"week"}}`,
		`{"schemaVersion":"calendar-v1","view":{"date":"2026-11-01","mode":"week"},"x":1}`,
	} {
		resp, raw := postJSON(t, srv.URL+SaveURL, map[string]any{"docId": "demo", "doc": bad})
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(raw, "E_BAD_DOC") {
			t.Errorf("save bad %s: status=%d body=%s", bad, resp.StatusCode, raw)
		}
	}
}

func TestEnvelopeStrictness(t *testing.T) {
	srv, _ := fullTestServer(t)
	for _, body := range []string{
		`{"docId":"demo","from":"2026-03-02","to":"2026-03-15"} {"docId":"demo"}`,
		`{"docId":"demo","from":"2026-03-02","to":"2026-03-15"} garbage`,
		`{not json`,
	} {
		resp, raw := postRaw(t, srv.URL+OccurrencesURL, body)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(raw, "E_BAD_JSON") {
			t.Errorf("envelope %q: status=%d body=%s", body, resp.StatusCode, raw)
		}
	}
	if resp, _ := postRaw(t, srv.URL+OccurrencesURL, "{\"docId\":\"demo\",\"from\":\"2026-03-02\",\"to\":\"2026-03-15\"}\n"); resp.StatusCode != http.StatusOK {
		t.Errorf("trailing newline: status=%d", resp.StatusCode)
	}
}

func TestRoutesDeniedWithoutCapability(t *testing.T) {
	app, _ := newTestApp(t)
	srv := httptest.NewServer(app.Router())
	defer srv.Close()

	deniedCtx := auth.WithTokenScopes(context.Background(), []string{"posts:read"})
	for _, url := range []string{OccurrencesURL, MoveURL, SaveURL} {
		payload := `{"docId":"demo","from":"2026-03-02","to":"2026-03-15"}`
		if url == MoveURL {
			payload = `{"docId":"demo","eventId":"gapend","date":"2026-03-08","dayDelta":0,"minuteDelta":30}`
		}
		req := httptest.NewRequest(http.MethodPost, url, strings.NewReader(payload)).WithContext(deniedCtx)
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		app.Router().ServeHTTP(w, req)
		var body struct{ Error, Capability string }
		_ = json.NewDecoder(w.Body).Decode(&body)
		if w.Code != http.StatusForbidden || body.Error != "E_CAPABILITY_DENIED" {
			t.Errorf("%s: status=%d body=%+v", url, w.Code, body)
		}
	}
	if resp, raw := postJSON(t, srv.URL+OccurrencesURL, map[string]any{"docId": "demo", "from": "2026-03-02", "to": "2026-03-15"}); resp.StatusCode != http.StatusOK {
		t.Errorf("anonymous /occurrences: status=%d body=%s", resp.StatusCode, raw)
	}
}

func TestWildcardCapabilitiesWork(t *testing.T) {
	srv, p := fullTestServer(t, WithCapabilities("*:*"))
	if resp, raw := postJSON(t, srv.URL+MoveURL, map[string]any{"docId": "demo", "eventId": "gapend", "date": "2026-03-08", "dayDelta": 0, "minuteDelta": 30}); resp.StatusCode != http.StatusOK {
		t.Fatalf("wildcard move: status=%d body=%s", resp.StatusCode, raw)
	}
	if !p.grantsCapability(CapDocWrite) || !p.grantsCapability(CapDocRead) {
		t.Errorf("grantsCapability under *:* returned false")
	}
}

func TestMoveHandlerHookReceivesOverrides(t *testing.T) {
	var seen []Override
	srv, _ := fullTestServer(t, WithDevGrantAll(), WithMoveHandler(func(_ context.Context, ov Override) error {
		seen = append(seen, ov)
		return nil
	}))
	if resp, raw := postJSON(t, srv.URL+MoveURL, map[string]any{"docId": "demo", "eventId": "gapend", "date": "2026-03-08", "dayDelta": 0, "minuteDelta": 60}); resp.StatusCode != http.StatusOK {
		t.Fatalf("move status=%d body=%s", resp.StatusCode, raw)
	}
	if len(seen) != 1 || seen[0].EventID != "gapend" || seen[0].Date != "2026-03-08" {
		t.Fatalf("move handler saw %+v", seen)
	}
}

func TestNormalizeDocDefaults(t *testing.T) {
	doc, err := normalizeDoc([]byte(`{"schemaVersion":"calendar-v1"}`))
	if err != nil || doc.View.Mode != "week" || doc.View.Date == "" {
		t.Fatalf("normalizeDoc = %+v err=%v", doc, err)
	}
}

// --- Occurrences, DST, conflicts, overrides, and moves ---

func TestDailySeriesStraddlingSpringForward(t *testing.T) {
	win := windowOf(t, []Event{nyEvent("standup", "2026-03-06T09:00", "2026-03-06T09:30", &RRule{Freq: "DAILY", Until: "2026-03-10"})}, "2026-03-06", "2026-03-10", nil)
	want := []struct{ date, utc string }{
		{"2026-03-06", "2026-03-06T14:00:00Z"},
		{"2026-03-07", "2026-03-07T14:00:00Z"},
		{"2026-03-08", "2026-03-08T13:00:00Z"},
		{"2026-03-09", "2026-03-09T13:00:00Z"},
		{"2026-03-10", "2026-03-10T13:00:00Z"},
	}
	if len(win.Occurrences) != len(want) {
		t.Fatalf("got %d occurrences, want %d", len(win.Occurrences), len(want))
	}
	var prev time.Time
	for i, w := range want {
		occ := win.Occurrences[i]
		if !strings.HasPrefix(occ.StartWall, w.date+"T09:00") || occ.StartUTC != w.utc || occ.DSTNote != "" {
			t.Errorf("occ[%d] = %+v want %+v", i, occ, w)
		}
		cur, _ := time.Parse(time.RFC3339, occ.StartUTC)
		if !prev.IsZero() && cur.Sub(prev) != 23*time.Hour && cur.Sub(prev) != 24*time.Hour {
			t.Errorf("occ[%d] gap = %v", i, cur.Sub(prev))
		}
		prev = cur
		if w.date == "2026-03-08" && occ.ZoneAbbr != "EDT" {
			t.Errorf("occ[%d].ZoneAbbr = %s, want EDT", i, occ.ZoneAbbr)
		}
	}
	if len(win.Transitions) != 1 || win.Transitions[0].Date != "2026-03-08" {
		t.Fatalf("transitions = %+v", win.Transitions)
	}
}

func TestDailySeriesStraddlingFallBack(t *testing.T) {
	win := windowOf(t, []Event{nyEvent("check", "2026-10-30T09:00", "2026-10-30T09:30", &RRule{Freq: "DAILY", Until: "2026-11-03"})}, "2026-10-30", "2026-11-03", nil)
	wantUTC := []string{"2026-10-30T13:00:00Z", "2026-10-31T13:00:00Z", "2026-11-01T14:00:00Z", "2026-11-02T14:00:00Z", "2026-11-03T14:00:00Z"}
	if len(win.Occurrences) != 5 {
		t.Fatalf("got %d occurrences, want 5", len(win.Occurrences))
	}
	for i, want := range wantUTC {
		if win.Occurrences[i].StartUTC != want || !strings.HasSuffix(win.Occurrences[i].StartWall, "T09:00") {
			t.Errorf("occ[%d] = %s/%s want %s", i, win.Occurrences[i].StartWall, win.Occurrences[i].StartUTC, want)
		}
	}
	sat, _ := time.Parse(time.RFC3339, win.Occurrences[1].StartUTC)
	sun, _ := time.Parse(time.RFC3339, win.Occurrences[2].StartUTC)
	if sun.Sub(sat) != 25*time.Hour || win.Occurrences[2].ZoneAbbr != "EST" {
		t.Errorf("fall-back gap=%v abbr=%s", sun.Sub(sat), win.Occurrences[2].ZoneAbbr)
	}
}

func TestEventSpanningSpringForwardGap(t *testing.T) {
	win := windowOf(t, []Event{nyEvent("gapend", "2026-03-08T01:30", "2026-03-08T02:00", nil)}, "2026-03-07", "2026-03-09", nil)
	occ := findOcc(t, win, "gapend/2026-03-08")
	if occ.StartUTC != "2026-03-08T06:30:00Z" || occ.EndWall != "2026-03-08T03:00" || durationMinutes(t, occ.StartUTC, occ.EndUTC) != 30 || !strings.Contains(occ.DSTNote, "end 02:00") || !strings.Contains(occ.DSTNote, "does not exist") {
		t.Errorf("gapend = %+v", occ)
	}
}

func TestEventEntirelyInsideTheGap(t *testing.T) {
	win := windowOf(t, []Event{nyEvent("ghost", "2026-03-08T02:10", "2026-03-08T02:40", nil)}, "2026-03-07", "2026-03-09", nil)
	occ := findOcc(t, win, "ghost/2026-03-08")
	if occ.StartUTC != "2026-03-08T07:10:00Z" || occ.EndUTC != "2026-03-08T07:40:00Z" || occ.StartWall != "2026-03-08T03:10" || occ.EndWall != "2026-03-08T03:40" || durationMinutes(t, occ.StartUTC, occ.EndUTC) != 30 || !strings.Contains(occ.DSTNote, "does not exist") {
		t.Errorf("ghost = %+v", occ)
	}
}

func TestThreeHourMeetingAcrossTheGapIsTwoRealHours(t *testing.T) {
	win := windowOf(t, []Event{nyEvent("spanner", "2026-03-08T01:30", "2026-03-08T04:30", nil)}, "2026-03-07", "2026-03-09", nil)
	occ := findOcc(t, win, "spanner/2026-03-08")
	if occ.StartUTC != "2026-03-08T06:30:00Z" || occ.EndUTC != "2026-03-08T08:30:00Z" || durationMinutes(t, occ.StartUTC, occ.EndUTC) != 120 || occ.DSTNote != "" {
		t.Errorf("spanner = %+v", occ)
	}
}

func TestAmbiguousHourEventUsesFirstOccurrence(t *testing.T) {
	win := windowOf(t, []Event{nyEvent("fold", "2026-11-01T01:30", "2026-11-01T02:30", nil)}, "2026-10-31", "2026-11-02", nil)
	occ := findOcc(t, win, "fold/2026-11-01")
	if occ.StartUTC != "2026-11-01T05:30:00Z" || occ.ZoneAbbr != "EDT" || occ.OffsetMin != -240 || durationMinutes(t, occ.StartUTC, occ.EndUTC) != 120 || !strings.Contains(occ.DSTNote, "occurs twice") || !strings.Contains(occ.DSTNote, "using the first") {
		t.Errorf("fold = %+v", occ)
	}
}

func TestAllDayAndMidnightEvents(t *testing.T) {
	win := windowOf(t, []Event{
		{ID: "offsite", Title: "Offsite", Start: "2026-03-12", End: "2026-03-14", AllDay: true, Zone: "America/New_York"},
		nyEvent("deploy", "2026-03-07T23:30", "2026-03-08T00:30", nil),
	}, "2026-03-06", "2026-03-15", nil)
	allday := findOcc(t, win, "offsite/2026-03-12")
	if allday.Days != 2 || allday.StartUTC != "2026-03-12T04:00:00Z" || allday.EndUTC != "2026-03-14T04:00:00Z" {
		t.Errorf("allday = %+v", allday)
	}
	deploy := findOcc(t, win, "deploy/2026-03-07")
	if !deploy.SpansMidnight || deploy.StartUTC != "2026-03-08T04:30:00Z" || deploy.EndUTC != "2026-03-08T05:30:00Z" {
		t.Errorf("deploy = %+v", deploy)
	}
}

func TestConflictDetectionOnInstants(t *testing.T) {
	win := windowOf(t, []Event{
		nyEvent("board", "2026-03-11T13:00", "2026-03-11T15:00", nil),
		nyEvent("one2one", "2026-03-11T14:30", "2026-03-11T15:30", nil),
		nyEvent("adjacent", "2026-03-11T15:30", "2026-03-11T16:00", nil),
		{ID: "holiday", Title: "Holiday", Start: "2026-03-11", End: "2026-03-12", AllDay: true, Zone: "America/New_York"},
	}, "2026-03-10", "2026-03-12", nil)
	if len(findOcc(t, win, "board/2026-03-11").ConflictIDs) != 2 || len(findOcc(t, win, "one2one/2026-03-11").ConflictIDs) != 2 || len(findOcc(t, win, "holiday/2026-03-11").ConflictIDs) != 3 {
		t.Errorf("unexpected conflict counts: %+v", win.Occurrences)
	}
	if adj := findOcc(t, win, "adjacent/2026-03-11").ConflictIDs; len(adj) != 1 || adj[0] != "holiday/2026-03-11" {
		t.Errorf("adjacent conflicts = %v", adj)
	}
	if len(win.Conflicts) != 4 {
		t.Fatalf("conflict pairs = %v, want 4", win.Conflicts)
	}
}

func TestSameSeriesInstancesNeverConflictWithThemselves(t *testing.T) {
	win := windowOf(t, []Event{nyEvent("long", "2026-03-06T22:00", "2026-03-07T23:00", &RRule{Freq: "DAILY", Until: "2026-03-09"})}, "2026-03-06", "2026-03-09", nil)
	for _, occ := range win.Occurrences {
		if len(occ.ConflictIDs) != 0 {
			t.Errorf("%s self-conflicted with %v", occ.ID, occ.ConflictIDs)
		}
	}
}

func TestOverrideMovesOneOccurrenceNotTheSeries(t *testing.T) {
	standup := nyEvent("standup", "2026-03-02T09:00", "2026-03-02T09:30", &RRule{Freq: "WEEKLY", ByDay: []string{"MO", "TU", "WE", "TH", "FR"}, Until: "2026-03-13"})
	overrides := map[overrideKey]Override{{"standup", "2026-03-11"}: {EventID: "standup", Date: "2026-03-11", Start: "2026-03-11T10:00", End: "2026-03-11T10:30"}}
	win := windowOf(t, []Event{standup}, "2026-03-09", "2026-03-13", overrides)
	if moved := findOcc(t, win, "standup/2026-03-11"); !strings.HasPrefix(moved.StartWall, "2026-03-11T10:00") || !moved.Exception {
		t.Errorf("moved = %+v", moved)
	}
	for _, d := range []string{"2026-03-09", "2026-03-10", "2026-03-12", "2026-03-13"} {
		if occ := findOcc(t, win, "standup/"+d); occ.Exception || !strings.HasSuffix(occ.StartWall, "T09:00") {
			t.Errorf("standup %s rewritten: %+v", d, occ)
		}
	}
}

func TestOverrideFiltersOnEffectiveDate(t *testing.T) {
	feb := nyEvent("audit", "2026-02-25T09:00", "2026-02-25T10:00", nil)
	overrides := map[overrideKey]Override{{"audit", "2026-02-25"}: {EventID: "audit", Date: "2026-02-25", Start: "2026-03-05T09:00", End: "2026-03-05T10:00"}}
	win := windowOf(t, []Event{feb}, "2026-03-01", "2026-03-10", overrides)
	if occ := findOcc(t, win, "audit/2026-02-25"); !strings.HasPrefix(occ.StartWall, "2026-03-05") {
		t.Errorf("effective start = %s", occ.StartWall)
	}
}

func TestMoveAcrossSpringForwardGap(t *testing.T) {
	ev := nyEvent("pre", "2026-03-08T01:30", "2026-03-08T02:00", nil)
	res := mustMove(t, ev, map[overrideKey]Override{}, moveReq("pre", "2026-03-08", 0, 60), []Event{ev})
	if res.RequestedWallMinutes != 60 || res.ActualWallMinutes != 120 || res.ElapsedMinutes != 60 ||
		res.Occurrence.StartWall != "2026-03-08T03:30" || res.Occurrence.EndWall != "2026-03-08T04:00" ||
		res.Occurrence.ZoneAbbr != "EDT" || res.Occurrence.OffsetMin != -240 ||
		!strings.Contains(res.Note, "does not exist") || res.Override.Start != "2026-03-08T03:30" {
		t.Errorf("move across gap = %+v", res)
	}
	win := windowOf(t, []Event{ev}, "2026-03-07", "2026-03-09", map[overrideKey]Override{res.Override.key(): res.Override})
	if after := findOcc(t, win, "pre/2026-03-08"); after.StartWall != "2026-03-08T03:30" {
		t.Fatalf("re-expanded = %+v", after)
	}
}

func TestMoveNormalDayIsBoring(t *testing.T) {
	ev := nyEvent("plain", "2026-03-09T10:00", "2026-03-09T11:00", nil)
	res := mustMove(t, ev, map[overrideKey]Override{}, moveReq("plain", "2026-03-09", 0, 90), []Event{ev})
	if res.RequestedWallMinutes != 90 || res.ActualWallMinutes != 90 || res.ElapsedMinutes != 90 || res.Note != "" || res.Occurrence.StartWall != "2026-03-09T11:30" || res.Occurrence.EndWall != "2026-03-09T12:30" {
		t.Errorf("normal move = %+v", res)
	}
}

func TestMoveIntoAmbiguousHourUsesFirst(t *testing.T) {
	ev := nyEvent("night", "2026-11-01T00:30", "2026-11-01T01:00", nil)
	res := mustMove(t, ev, map[overrideKey]Override{}, moveReq("night", "2026-11-01", 0, 60), []Event{ev})
	if res.Occurrence.StartWall != "2026-11-01T01:30" || res.Occurrence.ZoneAbbr != "EDT" || res.ElapsedMinutes != 60 || !strings.Contains(res.Note, "occurs twice") {
		t.Errorf("ambiguous move = %+v", res)
	}
}

func TestMoveAllDayByDaysOnly(t *testing.T) {
	ev := Event{ID: "offsite", Title: "Offsite", Start: "2026-03-12", End: "2026-03-14", AllDay: true, Zone: "America/New_York"}
	res := mustMove(t, ev, map[overrideKey]Override{}, moveReq("offsite", "2026-03-12", 1, 0), []Event{ev})
	if res.Occurrence.StartWall != "2026-03-13" || res.Occurrence.EndWall != "2026-03-15" || res.Occurrence.Days != 2 {
		t.Errorf("all-day move = %+v", res.Occurrence)
	}
	if _, err := applyMove(ev, map[overrideKey]Override{}, moveReq("offsite", "2026-03-12", 0, 30), []Event{ev}); err == nil {
		t.Errorf("all-day move with minuteDelta accepted")
	}
}

func TestMoveSeriesOccurrenceIdentityIsStable(t *testing.T) {
	standup := nyEvent("standup", "2026-03-02T09:00", "2026-03-02T09:30", &RRule{Freq: "WEEKLY", ByDay: []string{"MO", "TU", "WE", "TH", "FR"}, Until: "2026-03-13"})
	events, overrides := []Event{standup}, map[overrideKey]Override{}
	res1 := mustMove(t, standup, overrides, moveReq("standup", "2026-03-11", 1, 0), events)
	overrides[res1.Override.key()] = res1.Override
	res2 := mustMove(t, standup, overrides, moveReq("standup", "2026-03-11", 0, 60), events)
	if res2.Occurrence.ID != "standup/2026-03-11" || len(overrides) != 1 {
		t.Fatalf("id=%s overrides=%d", res2.Occurrence.ID, len(overrides))
	}
	win := windowOf(t, events, "2026-03-09", "2026-03-13", overrides)
	if thu := findOcc(t, win, "standup/2026-03-12"); !strings.HasSuffix(thu.StartWall, "T09:00") || thu.Exception {
		t.Errorf("Thursday rewritten: %+v", thu)
	}
}

func TestMoveUpdatesConflictsServerSide(t *testing.T) {
	a, b := nyEvent("a", "2026-03-09T10:00", "2026-03-09T11:00", nil), nyEvent("b", "2026-03-09T13:00", "2026-03-09T14:00", nil)
	res := mustMove(t, a, map[overrideKey]Override{}, moveReq("a", "2026-03-09", 0, 180), []Event{a, b})
	if len(res.Occurrence.ConflictIDs) != 1 || res.Occurrence.ConflictIDs[0] != "b/2026-03-09" {
		t.Errorf("conflicts = %v", res.Occurrence.ConflictIDs)
	}
}

func TestMoveUnknownOccurrenceFailsLoudly(t *testing.T) {
	ev := nyEvent("solo", "2026-03-09T10:00", "2026-03-09T11:00", nil)
	if _, err := applyMove(ev, map[overrideKey]Override{}, moveReq("solo", "2026-03-11", 0, 30), []Event{ev}); err == nil {
		t.Errorf("moving nonexistent occurrence succeeded")
	}
}

func TestBadEventDefinitionsFailLoudly(t *testing.T) {
	cases := []Event{
		{ID: "", Title: "x", Start: "2026-03-09T10:00", End: "2026-03-09T11:00", Zone: "America/New_York"},
		{ID: "z", Title: "x", Start: "2026-03-09T10:00", End: "2026-03-09T11:00", Zone: "Not/A Zone!"},
		{ID: "z", Title: "x", Start: "2026-03-09 10:00", End: "2026-03-09T11:00", Zone: "America/New_York"},
		{ID: "z", Title: "x", Start: "2026-03-09T11:00", End: "2026-03-09T10:00", Zone: "America/New_York"},
		{ID: "z", Title: "x", Start: "2026-03-09", End: "2026-03-09", AllDay: true, Zone: "America/New_York"},
		{ID: "z", Title: "x", Start: "2026-03-09T10:00", End: "2026-03-09T11:00", Zone: "America/New_York", RRule: &RRule{Freq: "YEARLY"}},
	}
	for i, ev := range cases {
		if err := ValidateEvent(ev); err == nil {
			t.Errorf("case %d accepted bad event %+v", i, ev)
		}
	}
	if _, err := buildOccurrences(cases, nil, mustDate(t, "2026-03-01"), mustDate(t, "2026-03-31")); err == nil {
		t.Errorf("buildOccurrences accepted bad definitions")
	}
}

// --- RRule expansion & validation ---

func TestDailyExpansionWithCount(t *testing.T) {
	assertSeries(t, "2026-03-05T10:00", "2026-03-05T10:30", &RRule{Freq: "DAILY", Count: 5}, "2026-12-31",
		"2026-03-05T10:00 2026-03-06T10:00 2026-03-07T10:00 2026-03-08T10:00 2026-03-09T10:00")
}

func TestDailyInterval(t *testing.T) {
	assertSeries(t, "2026-03-02T09:00", "2026-03-02T09:15", &RRule{Freq: "DAILY", Interval: 10, Count: 3}, "2026-12-31",
		"2026-03-02T09:00 2026-03-12T09:00 2026-03-22T09:00")
}

func TestDailyWithByDayFilter(t *testing.T) {
	assertSeries(t, "2026-03-02T09:00", "2026-03-02T09:15", &RRule{Freq: "DAILY", ByDay: []string{"MO", "WE", "FR"}, Count: 6}, "2026-12-31",
		"2026-03-02T09:00 2026-03-04T09:00 2026-03-06T09:00 2026-03-09T09:00 2026-03-11T09:00 2026-03-13T09:00")
}

func TestWeeklyByDay(t *testing.T) {
	assertSeries(t, "2026-03-02T09:00", "2026-03-02T09:30", &RRule{Freq: "WEEKLY", ByDay: []string{"MO", "WE", "FR"}}, "2026-03-15",
		"2026-03-02T09:00 2026-03-04T09:00 2026-03-06T09:00 2026-03-09T09:00 2026-03-11T09:00 2026-03-13T09:00")
}

func TestWeeklyWithoutByDayKeepsStartWeekday(t *testing.T) {
	assertSeries(t, "2026-03-04T09:00", "2026-03-04T09:30", &RRule{Freq: "WEEKLY"}, "2026-03-16", "2026-03-04T09:00 2026-03-11T09:00")
}

func TestWeeklyIntervalTwo(t *testing.T) {
	assertSeries(t, "2026-03-02T09:00", "2026-03-02T09:30", &RRule{Freq: "WEEKLY", Interval: 2, ByDay: []string{"MO"}}, "2026-04-01",
		"2026-03-02T09:00 2026-03-16T09:00 2026-03-30T09:00")
}

func TestMonthlyByDayOfMonthSkipsShortMonths(t *testing.T) {
	assertSeries(t, "2026-01-31T10:00", "2026-01-31T11:00", &RRule{Freq: "MONTHLY"}, "2026-04-30", "2026-01-31T10:00 2026-03-31T10:00")
}

func TestMonthlyNthWeekday(t *testing.T) {
	assertSeries(t, "2026-01-13T10:00", "2026-01-13T11:00", &RRule{Freq: "MONTHLY", ByDay: []string{"2TU"}}, "2026-04-30",
		"2026-01-13T10:00 2026-02-10T10:00 2026-03-10T10:00 2026-04-14T10:00")
}

func TestMonthlyLastWeekday(t *testing.T) {
	assertSeries(t, "2026-01-30T17:00", "2026-01-30T18:00", &RRule{Freq: "MONTHLY", ByDay: []string{"-1FR"}}, "2026-04-30",
		"2026-01-30T17:00 2026-02-27T17:00 2026-03-27T17:00 2026-04-24T17:00")
}

func TestMonthlyEveryWeekday(t *testing.T) {
	assertSeries(t, "2026-02-03T08:00", "2026-02-03T08:30", &RRule{Freq: "MONTHLY", ByDay: []string{"TU"}}, "2026-02-28",
		"2026-02-03T08:00 2026-02-10T08:00 2026-02-17T08:00 2026-02-24T08:00")
}

func TestUntilInclusive(t *testing.T) {
	assertSeries(t, "2026-03-02T09:00", "2026-03-02T09:30", &RRule{Freq: "WEEKLY", ByDay: []string{"MO"}, Until: "2026-03-09"}, "2026-12-31",
		"2026-03-02T09:00 2026-03-09T09:00")
}

func TestExpansionStartsAtDTSTART(t *testing.T) {
	assertSeries(t, "2026-03-04T09:00", "2026-03-04T09:30", &RRule{Freq: "WEEKLY", ByDay: []string{"MO", "WE"}, Count: 3}, "2026-12-31",
		"2026-03-04T09:00 2026-03-09T09:00 2026-03-11T09:00")
}

func TestValidateRRuleRejectsUnsupportedShapes(t *testing.T) {
	start, _ := parseWall("2026-03-02T09:00")
	for _, c := range []struct {
		name string
		r    RRule
		want string
	}{
		{"yearly", RRule{Freq: "YEARLY"}, "not in the supported set"},
		{"hourly", RRule{Freq: "HOURLY"}, "not in the supported set"},
		{"empty freq", RRule{}, "not in the supported set"},
		{"count and until", RRule{Freq: "DAILY", Count: 3, Until: "2026-04-01"}, "both COUNT"},
		{"negative interval", RRule{Freq: "DAILY", Interval: -1}, "negative"},
		{"negative count", RRule{Freq: "DAILY", Count: -2}, "negative"},
		{"huge count", RRule{Freq: "DAILY", Count: maxCount + 1}, "exceeds cap"},
		{"bad until", RRule{Freq: "DAILY", Until: "04/01/2026"}, "until"},
		{"until before start", RRule{Freq: "DAILY", Until: "2026-03-01"}, "before the event start"},
		{"bad byday code", RRule{Freq: "WEEKLY", ByDay: []string{"XX"}}, "not a weekday code"},
		{"bad byday ordinal", RRule{Freq: "MONTHLY", ByDay: []string{"9TU"}}, "out of range"},
		{"zero ordinal", RRule{Freq: "MONTHLY", ByDay: []string{"0TU"}}, "not a weekday code or an nth-weekday"},
		{"ordinal outside monthly", RRule{Freq: "WEEKLY", ByDay: []string{"2TU"}}, "only valid with MONTHLY"},
		{"too many byday", RRule{Freq: "WEEKLY", ByDay: []string{"MO", "TU", "WE", "TH", "FR", "SA", "SU", "MO"}}, "max"},
	} {
		err := validateRRule(c.r, start)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err=%v want %q", c.name, err, c.want)
		}
	}
}

func TestValidateRRuleAcceptsTheSubset(t *testing.T) {
	start, _ := parseWall("2026-03-02T09:00")
	for _, r := range []RRule{
		{Freq: "DAILY"}, {Freq: "daily"}, {Freq: "DAILY", Interval: 3}, {Freq: "DAILY", Count: 10},
		{Freq: "WEEKLY", ByDay: []string{"MO", "FR"}}, {Freq: "MONTHLY", ByDay: []string{"2TU", "-1FR"}}, {Freq: "MONTHLY", Until: "2027-01-01"},
	} {
		if err := validateRRule(r, start); err != nil {
			t.Errorf("validateRRule(%v): %v", r, err)
		}
	}
}

func TestWeekdayCodeRoundTrip(t *testing.T) {
	for wd := time.Sunday; wd <= time.Saturday; wd++ {
		if got, ok := weekdayFromCode(weekdayCode[wd]); !ok || got != wd {
			t.Fatalf("weekday code %s round-trip failed: %v %v", weekdayCode[wd], got, ok)
		}
	}
}

func TestDaysInMonth(t *testing.T) {
	for _, c := range []struct {
		y, want int
		m       time.Month
	}{
		{2026, 28, time.February}, {2024, 29, time.February}, {2026, 30, time.April}, {2026, 31, time.January},
	} {
		if got := daysInMonth(c.y, c.m); got != c.want {
			t.Errorf("daysInMonth(%d, %s) = %d, want %d", c.y, c.m, got, c.want)
		}
	}
}

// --- Timezone resolution & transitions ---

func TestResolveWallExact(t *testing.T) {
	for _, c := range []struct{ wall, zone, want string }{
		{"2026-03-09T09:00", "America/New_York", "2026-03-09T13:00:00Z"},
		{"2026-03-06T09:00", "America/New_York", "2026-03-06T14:00:00Z"},
		{"2026-03-08T01:30", "America/New_York", "2026-03-08T06:30:00Z"},
		{"2026-11-01T02:30", "America/New_York", "2026-11-01T07:30:00Z"},
		{"2026-03-08T09:00", "Asia/Kolkata", "2026-03-08T03:30:00Z"},
		{"2026-06-15T12:00", "UTC", "2026-06-15T12:00:00Z"},
	} {
		assertResolve(t, c.wall, c.zone, resExact, c.want)
	}
}

func TestResolveWallSpringForwardGap(t *testing.T) {
	got := assertResolve(t, "2026-03-08T02:30", "America/New_York", resGap, "2026-03-08T07:30:00Z")
	if disp := got.In(mustZone(t, "America/New_York")).Format(wallLayout); disp != "2026-03-08T03:30" {
		t.Fatalf("gap display = %s, want 2026-03-08T03:30", disp)
	}
}

func TestResolveWallFallBackFold(t *testing.T) {
	got := assertResolve(t, "2026-11-01T01:30", "America/New_York", resAmbiguous, "2026-11-01T05:30:00Z")
	if abbr, _ := zoneAt(got, mustZone(t, "America/New_York")); abbr != "EDT" {
		t.Fatalf("fold abbr = %s, want EDT", abbr)
	}
}

func TestResolveWallLordHoweHalfHourTransition(t *testing.T) {
	assertResolve(t, "2026-10-04T02:15", "Australia/Lord_Howe", resGap, "2026-10-03T15:45:00Z")
	assertResolve(t, "2026-04-05T01:45", "Australia/Lord_Howe", resAmbiguous, "2026-04-04T14:45:00Z")
}

func TestLoadZoneRejectsNonIANANames(t *testing.T) {
	for _, bad := range []string{"", "Local", "/etc/localtime", "../America/New_York", "UTC+2", "America//New_York"} {
		if _, err := loadZone(bad); err == nil {
			t.Errorf("loadZone(%q) accepted non-IANA name", bad)
		}
	}
	for _, ok := range []string{"UTC", "America/New_York", "Australia/Lord_Howe", "Asia/Kolkata"} {
		if _, err := loadZone(ok); err != nil {
			t.Errorf("loadZone(%q): %v", ok, err)
		}
	}
}

func TestTransitionsInRangeNewYork(t *testing.T) {
	ny := mustZone(t, "America/New_York")
	trs := transitionsInRange(ny, mustDate(t, "2026-03-01"), mustDate(t, "2026-03-31"))
	if len(trs) != 1 || trs[0].Date != "2026-03-08" || trs[0].Kind != "forward" || trs[0].DeltaMinutes != 60 ||
		trs[0].InstantUTC != "2026-03-08T07:00:00Z" || trs[0].WallFrom != "02:00" || trs[0].WallTo != "03:00" {
		t.Fatalf("March transition = %+v", trs)
	}
	trs = transitionsInRange(ny, mustDate(t, "2026-10-25"), mustDate(t, "2026-11-08"))
	if len(trs) != 1 || trs[0].Date != "2026-11-01" || trs[0].Kind != "back" || trs[0].DeltaMinutes != -60 || trs[0].InstantUTC != "2026-11-01T06:00:00Z" {
		t.Fatalf("November transition = %+v", trs)
	}
}

func TestTransitionsInRangeLordHoweThirtyMinutes(t *testing.T) {
	trs := transitionsInRange(mustZone(t, "Australia/Lord_Howe"), mustDate(t, "2026-10-01"), mustDate(t, "2026-10-31"))
	if len(trs) != 1 || trs[0].DeltaMinutes != 30 || trs[0].Kind != "forward" {
		t.Fatalf("Lord Howe transition = %+v", trs)
	}
}
