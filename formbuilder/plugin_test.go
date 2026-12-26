package formbuilder

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/battery/auth"
	"github.com/DonaldMurillo/gofastr/framework"
)

func sevenTypeDoc() Doc {
	return Doc{
		Version: SchemaVersion,
		Fields: []Field{
			{Type: "text", Name: "full_name", Label: "Full name", Required: true,
				Rules: Rules{MinLength: new(2.0), MaxLength: new(80.0), Pattern: `^[A-Z][a-z]+ [A-Z][a-z]+$`}},
			{Type: "email", Name: "email", Label: "Email", Required: true},
			{Type: "number", Name: "seats", Label: "Seats", Rules: Rules{Min: new(1.0), Max: new(20.0)}},
			{Type: "textarea", Name: "notes", Label: "Notes", Rules: Rules{MaxLength: new(200.0)}},
			{Type: "select", Name: "plan", Label: "Plan", Options: []string{"starter", "scale"}},
			{Type: "checkbox", Name: "terms", Label: "Accept terms", Required: true},
			{Type: "date", Name: "start", Label: "Start date"},
		},
	}
}

func validValues() url.Values {
	return url.Values{
		"full_name": {"Ada Lovelace"}, "email": {"ada@example.com"}, "seats": {"5"},
		"notes": {""}, "plan": {"starter"}, "terms": {"on"}, "start": {"2026-09-01"},
	}
}

func newTestServer(t *testing.T, opts ...Option) (*httptest.Server, *Plugin) {
	t.Helper()
	p := New(opts...)
	app := framework.NewApp(framework.WithConfig(framework.AppConfig{Name: "formbuilder-test"}))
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
	return newTestServer(t, WithDevGrantAll(), WithDemoPage())
}

func readResp(t *testing.T, resp *http.Response, err error, label string) (*http.Response, string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", label, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(raw)
}

func getBody(t *testing.T, srvURL, path string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Get(srvURL + path)
	return readResp(t, resp, err, "GET "+path)
}

func postJSON(t *testing.T, srvURL, path string, body any) (*http.Response, string) {
	t.Helper()
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	resp, err := http.Post(srvURL+path, "application/json", strings.NewReader(string(payload)))
	return readResp(t, resp, err, "POST "+path)
}

func postForm(t *testing.T, srvURL, path string, form url.Values) (*http.Response, string) {
	t.Helper()
	resp, err := http.PostForm(srvURL+path, form)
	return readResp(t, resp, err, "POST "+path)
}

func assertContainsAll(t *testing.T, hay string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(hay, w) {
			t.Errorf("missing %q", w)
		}
	}
}

func TestInitServesAssetsWithCorrectContentTypes(t *testing.T) {
	srv, _ := fullTestServer(t)
	for _, c := range []struct{ path, ct string }{
		{BuilderHTMLURL, "text/html; charset=utf-8"},
		{BuilderJSURL, "text/javascript; charset=utf-8"},
		{BuilderCSSURL, "text/css; charset=utf-8"},
		{AdapterScriptURL, "text/javascript; charset=utf-8"},
	} {
		resp, body := getBody(t, srv.URL, c.path)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != c.ct {
			t.Errorf("%s: status=%d ct=%q want 200 %q body=%s", c.path, resp.StatusCode, resp.Header.Get("Content-Type"), c.ct, body)
		}
	}
}

func TestFramedAssetsCarryHeaderRelaxation(t *testing.T) {
	srv, _ := fullTestServer(t)
	for _, path := range []string{BuilderHTMLURL, BuilderJSURL, BuilderCSSURL} {
		resp, _ := getBody(t, srv.URL, path)
		csp := resp.Header.Get("Content-Security-Policy")
		if !strings.Contains(csp, "connect-src 'none'") || !strings.Contains(csp, "sandbox allow-scripts") ||
			resp.Header.Get("Cross-Origin-Resource-Policy") != "cross-origin" {
			t.Errorf("%s: csp=%q corp=%q", path, csp, resp.Header.Get("Cross-Origin-Resource-Policy"))
		}
	}
}

func TestDemoPagesContainMountBrokerAndLiveLink(t *testing.T) {
	srv, _ := fullTestServer(t)
	_, design := getBody(t, srv.URL, DemoURL)
	assertContainsAll(t, design, `data-fui-plugin="formbuilder"`, `<script src="`+pluginhost.BrokerScriptURL, `<script src="`+AdapterScriptURL, `href="/formbuilder/live"`, "schema formbuilder-v1")
	resp, live := getBody(t, srv.URL, LiveURL)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("live GET status=%d", resp.StatusCode)
	}
	assertContainsAll(t, live, `id="fb-verdict" data-verdict="fresh"`, "<form", "fui-form")
}

func TestMountPublishesFieldName(t *testing.T) {
	html := string(Mount(MountConfig{DocID: "orders", Field: "orders_schema", Doc: `{"version":"formbuilder-v1","fields":[]}`}))
	assertContainsAll(t, html, `data-fui-plugin="formbuilder"`, `data-fui-plugin-docid="orders"`, `data-fui-plugin-field="orders_schema"`, `<input type="hidden" name="orders_schema">`)
}

func TestSaveValidatesNormalisesAndRoundTrips(t *testing.T) {
	srv, p := fullTestServer(t)
	doc := sevenTypeDoc()
	resp, body := postJSON(t, srv.URL, SaveURL, map[string]any{"docId": "demo", "doc": doc, "schemaVersion": SchemaVersion})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("save status=%d body=%s", resp.StatusCode, body)
	}
	var saved struct {
		Fields int
		Rules  float64
	}
	if err := json.Unmarshal([]byte(body), &saved); err != nil || saved.Fields != 7 || saved.Rules != 9 {
		t.Fatalf("saved=%+v err=%v", saved, err)
	}
	got, ok := p.LoadDoc(nil, "demo")
	if !ok {
		t.Fatal("doc not persisted")
	}
	var back Doc
	if err := json.Unmarshal([]byte(got), &back); err != nil || len(back.Fields) != len(doc.Fields) {
		t.Fatalf("round trip: err=%v len=%d", err, len(back.Fields))
	}
	for i := range doc.Fields {
		if back.Fields[i].Name != doc.Fields[i].Name || back.Fields[i].Type != doc.Fields[i].Type {
			t.Errorf("field %d mismatch", i)
		}
	}
	resp2, _ := postJSON(t, srv.URL, SaveURL, map[string]any{"docId": "noversion", "doc": Doc{Fields: []Field{{Type: "text", Name: "anon"}}}})
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("versionless save failed")
	}
	nv, _ := p.LoadDoc(nil, "noversion")
	assertContainsAll(t, nv, `"formbuilder-v1"`, `"label":"anon"`)
}

func TestSaveRefusesBadSchemas(t *testing.T) {
	srv, p := fullTestServer(t)
	if resp, body := postJSON(t, srv.URL, SaveURL, map[string]any{"docId": "demo", "doc": sevenTypeDoc()}); resp.StatusCode != 200 {
		t.Fatalf("seed save failed: %d %s", resp.StatusCode, body)
	}
	before, _ := p.LoadDoc(nil, "demo")
	mut := func(fn func(*Doc)) Doc { d := sevenTypeDoc(); fn(&d); return d }
	many := make([]Field, maxFields+1)
	for i := range many {
		many[i] = Field{Type: "text", Name: fmt.Sprintf("f_%c_%03d", 'a'+i%26, i), Label: "F"}
	}
	for _, c := range []struct {
		name string
		doc  Doc
		code string
	}{
		{"unknown field type", mut(func(d *Doc) { d.Fields[0].Type = "dropdown" }), ErrUnknownFieldType},
		{"duplicate name", mut(func(d *Doc) { d.Fields[1].Name = "full_name" }), ErrDuplicateName},
		{"empty name", mut(func(d *Doc) { d.Fields[0].Name = "" }), ErrEmptyName},
		{"invalid name (uppercase)", mut(func(d *Doc) { d.Fields[0].Name = "FullName" }), ErrInvalidName},
		{"invalid name (leading digit)", mut(func(d *Doc) { d.Fields[0].Name = "1name" }), ErrInvalidName},
		{"invalid name (hyphen)", mut(func(d *Doc) { d.Fields[0].Name = "full-name" }), ErrInvalidName},
		{"uncompilable pattern", mut(func(d *Doc) { d.Fields[0].Rules.Pattern = "([unclosed" }), ErrBadRule},
		{"inverted range", mut(func(d *Doc) { d.Fields[2].Rules.Min, d.Fields[2].Rules.Max = new(20.0), new(1.0) }), ErrBadRule},
		{"inverted lengths", mut(func(d *Doc) { d.Fields[0].Rules.MinLength, d.Fields[0].Rules.MaxLength = new(80.0), new(2.0) }), ErrBadRule},
		{"negative minLength", mut(func(d *Doc) { d.Fields[0].Rules.MinLength = new(-1.0) }), ErrBadRule},
		{"fractional minLength", mut(func(d *Doc) { d.Fields[0].Rules.MinLength = new(2.5) }), ErrBadRule},
		{"length rule on number", mut(func(d *Doc) { d.Fields[2].Rules.MinLength = new(1.0) }), ErrBadRule},
		{"range rule on text", mut(func(d *Doc) { d.Fields[0].Rules.Min = new(1.0) }), ErrBadRule},
		{"pattern on date", mut(func(d *Doc) { d.Fields[6].Rules.Pattern = "^2" }), ErrBadRule},
		{"markup in label", mut(func(d *Doc) { d.Fields[0].Label = "<b>bold</b>" }), ErrMarkup},
		{"markup in help", mut(func(d *Doc) { d.Fields[0].Help = "use < 10 chars" }), ErrMarkup},
		{"markup in option", mut(func(d *Doc) { d.Fields[4].Options = []string{"<img src=x>"} }), ErrMarkup},
		{"unknown version", Doc{Version: "formbuilder-v2", Fields: sevenTypeDoc().Fields[:1]}, ErrUnknownVersion},
		{"select without options", mut(func(d *Doc) { d.Fields[4].Options = nil }), ErrBadSelect},
		{"select with empty option", mut(func(d *Doc) { d.Fields[4].Options = []string{"starter", ""} }), ErrBadSelect},
		{"options on a text field", mut(func(d *Doc) { d.Fields[0].Options = []string{"a"} }), ErrBadSelect},
		{"too many fields", Doc{Version: SchemaVersion, Fields: many}, ErrTooManyFields},
	} {
		resp, body := postJSON(t, srv.URL, SaveURL, map[string]any{"docId": "demo", "doc": c.doc})
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, `"error":"`+c.code+`"`) {
			t.Errorf("%s: status=%d body=%s want 400 %s", c.name, resp.StatusCode, body, c.code)
		}
		if after, _ := p.LoadDoc(nil, "demo"); after != before {
			t.Errorf("%s: store mutated on refusal", c.name)
		}
	}
}

func TestSaveRejectsTrailingData(t *testing.T) {
	srv, _ := fullTestServer(t)
	r1, err1 := http.Post(srv.URL+SaveURL, "application/json", strings.NewReader(`{"docId":"x","doc":null} {"docId":"y"}`))
	resp, raw := readResp(t, r1, err1, "POST trailing object")
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(raw, ErrBadJSON) {
		t.Errorf("trailing object: %d %s", resp.StatusCode, raw)
	}
	r2, err2 := http.Post(srv.URL+SaveURL, "application/json", strings.NewReader("{\"docId\":\"trailingws\",\"doc\":{\"version\":\"formbuilder-v1\",\"fields\":[]}}\n"))
	resp2, raw2 := readResp(t, r2, err2, "POST trailing newline")
	if resp2.StatusCode != http.StatusOK {
		t.Errorf("trailing newline: %d %s", resp2.StatusCode, raw2)
	}
}

func TestSavedDocContainsNoMarkup(t *testing.T) {
	srv, p := fullTestServer(t)
	postJSON(t, srv.URL, SaveURL, map[string]any{"docId": "demo", "doc": sevenTypeDoc()})
	got, ok := p.LoadDoc(nil, "demo")
	if !ok || strings.Contains(got, "<") {
		t.Fatalf("persisted doc ok=%v body=%s", ok, got)
	}
	for _, key := range []string{"html", "markup", "innerhtml"} {
		if strings.Contains(strings.ToLower(got), `"`+key+`"`) {
			t.Errorf("persisted doc carries %q", key)
		}
	}
}

func TestLiveFormRendersAllSevenTypes(t *testing.T) {
	srv, _ := fullTestServer(t)
	postJSON(t, srv.URL, SaveURL, map[string]any{"docId": "demo", "doc": sevenTypeDoc()})
	_, body := getBody(t, srv.URL, LiveURL)
	assertContainsAll(t, body, `type="text"`, `type="email"`, `type="number"`, `type="date"`, "<textarea", "<select", `type="checkbox"`, `name="full_name"`, `name="seats"`, `name="terms"`)
}

func TestLiveFormServerRejectsRuleViolations(t *testing.T) {
	srv, _ := fullTestServer(t)
	postJSON(t, srv.URL, SaveURL, map[string]any{"docId": "demo", "doc": sevenTypeDoc()})
	bad := url.Values{
		"full_name": {""}, "email": {"not-an-email"}, "seats": {"99"},
		"notes": {strings.Repeat("x", 201)}, "plan": {"enterprise"}, "start": {"31-12-2026"},
	}
	resp, body := postForm(t, srv.URL, LiveURL, bad)
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("invalid POST status=%d want 422", resp.StatusCode)
	}
	assertContainsAll(t, body, `data-verdict="rejected"`, "This field is required.", "Enter a valid email address.", "Must be at most 20.", "Use at most 200 characters.", "Choose one of the listed options.", "This box must be checked.", "Enter a date as YYYY-MM-DD.")
	if strings.Contains(body, `data-verdict="accepted"`) || strings.Contains(body, "accepted by Go") {
		t.Error("invalid POST produced accepted view")
	}
	patternBad := validValues()
	patternBad.Set("full_name", "ada lovelace")
	if respP, bodyP := postForm(t, srv.URL, LiveURL, patternBad); respP.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(bodyP, "does not match the required pattern") {
		t.Fatalf("pattern refusal failed: %d", respP.StatusCode)
	}
	resp2, body2 := postForm(t, srv.URL, LiveURL, validValues())
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("valid POST status=%d", resp2.StatusCode)
	}
	assertContainsAll(t, body2, `data-verdict="accepted"`, "Ada Lovelace", "ada@example.com")
}

func TestLiveFormEnforcesSelectMembershipOnOptionalField(t *testing.T) {
	srv, _ := fullTestServer(t)
	postJSON(t, srv.URL, SaveURL, map[string]any{"docId": "demo", "doc": sevenTypeDoc()})
	bad := validValues()
	bad.Set("plan", "not-a-plan")
	if resp, body := postForm(t, srv.URL, LiveURL, bad); resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, "Choose one of the listed options.") {
		t.Fatalf("foreign option: status=%d", resp.StatusCode)
	}
}

func TestLiveFormFallsBackToDemoDocThenSavedDoc(t *testing.T) {
	srv, _ := fullTestServer(t)
	_, body := getBody(t, srv.URL, LiveURL)
	assertContainsAll(t, body, `name="full_name"`, `name="pitch"`)
	postJSON(t, srv.URL, SaveURL, map[string]any{"docId": "demo", "doc": Doc{Version: SchemaVersion, Fields: []Field{{Type: "text", Name: "only_field", Label: "Only field"}}}})
	_, body2 := getBody(t, srv.URL, LiveURL)
	if !strings.Contains(body2, `name="only_field"`) || strings.Contains(body2, `name="pitch"`) {
		t.Error("live page did not switch to saved schema")
	}
}

func TestRouteDeniedWithoutCapability(t *testing.T) {
	srv, _ := newTestServer(t)
	req := httptest.NewRequest(http.MethodPost, SaveURL, strings.NewReader(`{"docId":"demo","doc":null}`)).
		WithContext(auth.WithTokenScopes(context.Background(), []string{"posts:read"}))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	srv.Config.Handler.ServeHTTP(rec, req)
	var body struct{ Error string }
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != http.StatusForbidden || body.Error != "E_CAPABILITY_DENIED" {
		t.Errorf("got %d %q, want 403 E_CAPABILITY_DENIED", rec.Code, body.Error)
	}
}

func TestManifestInvariants(t *testing.T) {
	_, p := fullTestServer(t)
	m := p.Manifest()
	if m.Isolation != pluginhost.IsolationSandboxOpaque || len(m.Sandbox) != 1 || m.Sandbox[0] != "allow-scripts" || m.Schema != SchemaVersion || m.Entry != BuilderHTMLURL {
		t.Errorf("manifest invariant failed: %+v", m)
	}
}
