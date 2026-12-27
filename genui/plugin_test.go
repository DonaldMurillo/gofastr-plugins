package genui

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/battery/auth"
	"github.com/DonaldMurillo/gofastr/framework"
)

func newTestApp(t *testing.T, opts ...Option) (*framework.App, *Plugin) {
	t.Helper()
	p := New(opts...)
	app := framework.NewApp(framework.WithConfig(framework.AppConfig{Name: "genui-test"}))
	app.RegisterPlugin(p)
	if err := app.InitPlugins(); err != nil {
		t.Fatalf("InitPlugins: %v", err)
	}
	return app, p
}

func fullTestApp(t *testing.T, opts ...Option) (*framework.App, *Plugin) {
	t.Helper()
	return newTestApp(t, append([]Option{WithDevGrantAll()}, opts...)...)
}

type scriptComposer struct {
	block chan struct{}
	comp  Composition
	err   error
}

func (c *scriptComposer) Compose(context.Context, string, Registry) (Composition, error) {
	if c.block != nil {
		<-c.block
	}
	return c.comp, c.err
}

func doJSONReq(t *testing.T, h http.Handler, ctx context.Context, method, url, body string) (int, map[string]any) {
	t.Helper()
	var r io.Reader
	if body != "" {
		r = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, url, r).WithContext(ctx)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func postCompose(t *testing.T, h http.Handler, ctx context.Context, prompt string) (int, map[string]any) {
	t.Helper()
	body := `{"prompt":` + mustJSON(prompt) + `}`
	if strings.HasPrefix(prompt, "\x00") {
		body = prompt[1:]
	}
	return doJSONReq(t, h, ctx, http.MethodPost, ComposeURL, body)
}

func getComposition(t *testing.T, h http.Handler, ctx context.Context, id string) (int, map[string]any) {
	t.Helper()
	return doJSONReq(t, h, ctx, http.MethodGet, CompositionBaseURL+"/"+id, "")
}

func awaitState(t *testing.T, h http.Handler, id string) map[string]any {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		status, body := getComposition(t, h, context.Background(), id)
		if status != http.StatusOK {
			t.Fatalf("GET /composition/%s: status=%d body=%v", id, status, body)
		}
		if body["state"] != statePending {
			return body
		}
		if time.Now().After(deadline) {
			t.Fatalf("composition %s never left pending", id)
		}
	}
}

func composeNow(t *testing.T, h http.Handler, prompt string) (string, map[string]any) {
	t.Helper()
	status, body := postCompose(t, h, context.Background(), prompt)
	id, _ := body["id"].(string)
	if status != http.StatusOK || id == "" {
		t.Fatalf("POST /compose: status=%d body=%v", status, body)
	}
	return id, awaitState(t, h, id)
}

func mustJSON(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func canonicalJSON(t *testing.T, v any) string {
	t.Helper()
	var round any
	if err := json.Unmarshal([]byte(mustJSON(v)), &round); err != nil {
		t.Fatalf("round-trip: %v", err)
	}
	return mustJSON(round)
}

func stackNode() *Node {
	return &Node{Component: "Stack", Props: map[string]any{"gap": "md", "direction": "column"}}
}

func briefExample() Composition {
	return Composition{
		SchemaVersion: SchemaVersion,
		Root: &Node{
			Component: "Stack", Props: map[string]any{"gap": "lg", "direction": "column"},
			Children: []Node{
				{Component: "Heading", Props: map[string]any{"text": "Q3 revenue", "level": 2}},
				{Component: "Stat", Props: map[string]any{"label": "Revenue", "value": "$1.2M", "delta": 12.5}},
				{Component: "Button", Props: map[string]any{"label": "Export"}, Action: "export"},
			},
		},
	}
}

func httpGet(t *testing.T, url string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(raw)
}

func TestValidateRejections(t *testing.T) {
	cases := []struct {
		name               string
		mutate             func(*Composition)
		wantCode, wantPath string
	}{
		{"wrong schema version", func(c *Composition) { c.SchemaVersion = "genui-v2" }, ErrBadVersion, "schemaVersion"},
		{"missing root", func(c *Composition) { c.Root = nil }, ErrNoRoot, "root"},
		{"unknown component at root", func(c *Composition) { c.Root.Component = "Marquee" }, ErrUnknownComponent, "root"},
		{"empty component name", func(c *Composition) { c.Root.Children[1].Component = "" }, ErrUnknownComponent, "root.children[1]"},
		{"unknown prop", func(c *Composition) { c.Root.Children[2].Props["tone"] = "good" }, ErrUnknownProp, "root.children[2].props.tone"},
		{"wrong prop type string for int", func(c *Composition) { c.Root.Children[0].Props["level"] = "2" }, ErrPropType, "root.children[0].props.level"},
		{"wrong prop type number for string", func(c *Composition) { c.Root.Children[0].Props["text"] = 7 }, ErrPropType, "root.children[0].props.text"},
		{"null prop value", func(c *Composition) { c.Root.Children[0].Props["text"] = nil }, ErrPropType, "root.children[0].props.text"},
		{"non-integral int", func(c *Composition) { c.Root.Children[0].Props["level"] = 2.5 }, ErrPropType, "root.children[0].props.level"},
		{"int out of range", func(c *Composition) { c.Root.Children[0].Props["level"] = 9 }, ErrPropValue, "root.children[0].props.level"},
		{"enum value outside vocabulary", func(c *Composition) { c.Root.Props["gap"] = "huge" }, ErrPropValue, "root.props.gap"},
		{"string over the rune cap", func(c *Composition) { c.Root.Children[0].Props["text"] = strings.Repeat("x", MaxStringRunes+1) }, ErrPropValue, "root.children[0].props.text"},
		{"missing required prop", func(c *Composition) { delete(c.Root.Children[0].Props, "text") }, ErrRequiredProp, "root.children[0].props.text"},
		{"missing required prop on empty props object", func(c *Composition) { c.Root.Children[0].Props = nil }, ErrRequiredProp, "root.children[0].props.text"},
		{"children on a component that does not accept them", func(c *Composition) {
			c.Root.Children[2].Children = []Node{{Component: "Text", Props: map[string]any{"text": "inside a button"}}}
		}, ErrChildren, "root.children[2].children"},
		{"action outside the allow-list", func(c *Composition) { c.Root.Children[2].Action = "delete-everything" }, ErrAction, "root.children[2].action"},
		{"table cell of wrong type", func(c *Composition) {
			c.Root.Children[1].Component = "Table"
			c.Root.Children[1].Props = map[string]any{"columns": []any{"Plan", "Price"}, "rows": []any{[]any{"Team", 29}}}
		}, ErrPropType, "root.children[1].props.rows[0][1]"},
		{"table row that is not an array", func(c *Composition) {
			c.Root.Children[1].Component = "Table"
			c.Root.Children[1].Props = map[string]any{"columns": []any{"Plan"}, "rows": []any{"Team"}}
		}, ErrPropType, "root.children[1].props.rows[0]"},
		{"table column of wrong type", func(c *Composition) {
			c.Root.Children[1].Component = "Table"
			c.Root.Children[1].Props = map[string]any{"columns": []any{"Plan", 3}, "rows": []any{[]any{"Team"}}}
		}, ErrPropType, "root.children[1].props.columns[1]"},
		{"action on a component that does not carry one", func(c *Composition) { c.Root.Children[0].Action = "export" }, ErrAction, "root.children[0].action"},
		{"missing required numeric prop", func(c *Composition) { delete(c.Root.Children[0].Props, "level") }, ErrRequiredProp, "root.children[0].props.level"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := briefExample()
			tc.mutate(&c)
			err := Validate(c, DefaultRegistry(), DefaultActions())
			ve, ok := err.(*ValidationError)
			if !ok {
				t.Fatalf("err = %T (%v), want *ValidationError", err, err)
			}
			if ve.Code != tc.wantCode || ve.Path != tc.wantPath || !strings.Contains(ve.Error(), tc.wantPath) {
				t.Errorf("got (%q, %q, %q), want (%q, %q)", ve.Code, ve.Path, ve.Error(), tc.wantCode, tc.wantPath)
			}
		})
	}
}

func TestValidateAcceptsBriefExample(t *testing.T) {
	raw := `{"schemaVersion":"genui-v1","root":{"component":"Stack","props":{"gap":"lg","direction":"column"},"children":[{"component":"Heading","props":{"text":"Q3 revenue","level":2}},{"component":"Stat","props":{"label":"Revenue","value":"$1.2M","delta":12.5}},{"component":"Button","props":{"label":"Export"},"action":"export"}]}}`
	var c Composition
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if err := Validate(c, DefaultRegistry(), DefaultActions()); err != nil {
		t.Fatalf("brief example: %v", err)
	}
}

func TestValidateDepthBound(t *testing.T) {
	build := func(depth int) Composition {
		c := Composition{SchemaVersion: SchemaVersion, Root: stackNode()}
		for cur, i := c.Root, 1; i < depth; i++ {
			cur.Children = []Node{*stackNode()}
			cur = &cur.Children[0]
		}
		return c
	}
	if err := Validate(build(MaxDepth), DefaultRegistry(), DefaultActions()); err != nil {
		t.Fatalf("depth %d: %v", MaxDepth, err)
	}
	ve := Validate(build(MaxDepth+1), DefaultRegistry(), DefaultActions()).(*ValidationError)
	if want := "root" + strings.Repeat(".children[0]", MaxDepth); ve.Code != ErrDepth || ve.Path != want {
		t.Errorf("got (%q, %q), want (%q, %q)", ve.Code, ve.Path, ErrDepth, want)
	}
}

func TestValidateNodeCountBound(t *testing.T) {
	build := func(n int) Composition {
		c := Composition{SchemaVersion: SchemaVersion, Root: stackNode()}
		for range n {
			c.Root.Children = append(c.Root.Children, Node{Component: "Text", Props: map[string]any{"text": "n"}})
		}
		return c
	}
	if err := Validate(build(MaxNodes-1), DefaultRegistry(), DefaultActions()); err != nil {
		t.Fatalf("%d nodes: %v", MaxNodes, err)
	}
	ve := Validate(build(MaxNodes), DefaultRegistry(), DefaultActions()).(*ValidationError)
	if want := fmt.Sprintf("root.children[%d]", MaxNodes-1); ve.Code != ErrNodeCount || ve.Path != want {
		t.Errorf("got (%q, %q), want (%q, %q)", ve.Code, ve.Path, ErrNodeCount, want)
	}
}

func TestValidateUnknownPropPathOnDeepNode(t *testing.T) {
	c := briefExample()
	deep := c.Root
	for range 3 {
		deep.Children = []Node{*stackNode()}
		deep = &deep.Children[0]
	}
	deep.Props = map[string]any{"gap": "md", "dangerouslySetInnerHTML": "<b>hi</b>"}
	ve := Validate(c, DefaultRegistry(), DefaultActions()).(*ValidationError)
	if want := "root.children[0].children[0].children[0].props.dangerouslySetInnerHTML"; ve.Code != ErrUnknownProp || ve.Path != want {
		t.Errorf("got (%q, %q), want (%q, %q)", ve.Code, ve.Path, ErrUnknownProp, want)
	}
}

func TestRegistryVocabulary(t *testing.T) {
	reg := DefaultRegistry()
	want := []string{"Stack", "Card", "Heading", "Text", "Stat", "Badge", "Table", "Button"}
	if !reflect.DeepEqual(reg.Names(), want) {
		t.Fatalf("names = %v, want %v", reg.Names(), want)
	}
	accepting := map[string]bool{"Stack": true, "Card": true}
	for _, name := range want {
		spec, ok := reg.Lookup(name)
		if !ok || spec.AcceptsChildren != accepting[name] {
			t.Errorf("%s: ok=%v accepts=%v", name, ok, spec.AcceptsChildren)
		}
	}
	if _, ok := reg.Lookup("Marquee"); ok {
		t.Error("Lookup(Marquee) must miss")
	}
	if btn, _ := reg.Lookup("Button"); len(btn.Props) != 2 || btn.Props[0].Name != "label" || !btn.Props[0].Required || !btn.CarriesAction {
		t.Errorf("unexpected Button spec: %+v", btn)
	}
}

func TestRegistryMatchesAdapterCopy(t *testing.T) {
	m := regexp.MustCompile(`KNOWN_COMPONENTS = \[([^\]]*)\]`).FindSubmatch(adapterJSBytes)
	if m == nil {
		t.Fatal("adapter.js lost KNOWN_COMPONENTS")
	}
	var names []string
	for _, g := range regexp.MustCompile(`"([A-Za-z]+)"`).FindAllStringSubmatch(string(m[1]), -1) {
		names = append(names, g[1])
	}
	if !reflect.DeepEqual(names, DefaultRegistry().Names()) {
		t.Fatalf("adapter=%v want=%v", names, DefaultRegistry().Names())
	}
}

func TestFrameRegistryNamesMatch(t *testing.T) {
	var sb strings.Builder
	seen := false
	for _, dir := range []string{"js", "assets"} {
		_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			switch filepath.Ext(path) {
			case ".js", ".ts", ".jsx", ".tsx", ".mjs":
				if b, rerr := os.ReadFile(path); rerr == nil && !strings.Contains(string(b), "@gofastr-placeholder") {
					sb.Write(b)
					seen = true
				}
			}
			return nil
		})
	}
	if !seen {
		t.Skip("frame sources not landed yet")
	}
	for _, name := range DefaultRegistry().Names() {
		if !regexp.MustCompile(`\b` + regexp.QuoteMeta(name) + `\b`).MatchString(sb.String()) {
			t.Errorf("frame sources never name %q", name)
		}
	}
}

func TestFixturesAllValidate(t *testing.T) {
	fc, seen := FixtureComposer{}, map[string]bool{}
	for _, p := range []string{"show me Q3 revenue", "compare the plans", "what is the system status", "translationese quantum frobnicate"} {
		comp, err := fc.Compose(context.Background(), p, DefaultRegistry())
		if err != nil || Validate(comp, DefaultRegistry(), DefaultActions()) != nil {
			t.Fatalf("fixture %q failed: err=%v", p, err)
		}
		seen[comp.Root.Component] = true
	}
	if !seen["Stack"] || !seen["Card"] {
		t.Errorf("seen roots = %v, want Stack and Card", seen)
	}
}

func TestFixtureComposerDeterministic(t *testing.T) {
	a, _ := FixtureComposer{}.Compose(context.Background(), "Q3 revenue please", DefaultRegistry())
	b, _ := FixtureComposer{}.Compose(context.Background(), "Q3 revenue please", DefaultRegistry())
	if mustJSON(a) != mustJSON(b) {
		t.Error("same prompt yielded different compositions")
	}
}

func TestFixtureComposerFallbackIsACard(t *testing.T) {
	comp, err := FixtureComposer{}.Compose(context.Background(), "zzz-unmatched-zzz", DefaultRegistry())
	if err != nil || comp.Root.Component != "Card" || !strings.HasPrefix(comp.Root.Children[0].Props["text"].(string), "I did not understand") {
		t.Fatalf("unexpected fallback: comp=%+v err=%v", comp, err)
	}
}

func TestCapabilityGate(t *testing.T) {
	enforcing, granted := New(), New(WithDevGrantAll())
	reqWith := func(scopes ...string) *http.Request {
		return httptest.NewRequest(http.MethodPost, ComposeURL, nil).WithContext(auth.WithTokenScopes(context.Background(), scopes))
	}
	denied := reqWith("posts:read")
	if enforcing.allow(denied, CapCompose) || !enforcing.allow(reqWith(CapCompose), CapCompose) ||
		!enforcing.allow(reqWith("genui:*"), CapCompose) || !granted.allow(denied, CapCompose) {
		t.Error("capability gate mismatch")
	}
}

func TestComposeRouteGated(t *testing.T) {
	app, _ := newTestApp(t)
	h := app.Router()
	ctx := auth.WithTokenScopes(context.Background(), []string{"posts:read"})
	if st, body := postCompose(t, h, ctx, "hello"); st != http.StatusForbidden || body["error"] != "E_CAPABILITY_DENIED" {
		t.Fatalf("POST denial: %d %v", st, body)
	}
	if st, body := getComposition(t, h, ctx, "whatever"); st != http.StatusForbidden || body["error"] != "E_CAPABILITY_DENIED" {
		t.Fatalf("GET denial: %d %v", st, body)
	}
	if st, _ := postCompose(t, h, context.Background(), "hello"); st != http.StatusOK {
		t.Errorf("anonymous POST = %d, want 200", st)
	}
}

func TestComposeLifecycle(t *testing.T) {
	script := &scriptComposer{block: make(chan struct{}), comp: briefExample()}
	app, _ := fullTestApp(t, WithComposer(script))
	h := app.Router()
	st, body := postCompose(t, h, context.Background(), "anything")
	id, _ := body["id"].(string)
	if st != http.StatusOK || len(id) != 16 {
		t.Fatalf("POST /compose: status=%d id=%q", st, id)
	}
	if st, b := getComposition(t, h, context.Background(), id); st != http.StatusOK || b["state"] != statePending {
		t.Fatalf("before release: %d %v", st, b)
	}
	close(script.block)
	final := awaitState(t, h, id)
	if final["state"] != stateReady || canonicalJSON(t, final["tree"]) != canonicalJSON(t, script.comp) {
		t.Fatalf("final = %v", final)
	}
	if _, again := getComposition(t, h, context.Background(), id); again["state"] != stateReady {
		t.Errorf("re-read state = %v", again["state"])
	}
}

func TestComposeFailedState(t *testing.T) {
	t.Run("composer error", func(t *testing.T) {
		app, _ := fullTestApp(t, WithComposer(&scriptComposer{err: fmt.Errorf("model unavailable")}))
		_, final := composeNow(t, app.Router(), "anything")
		if final["state"] != stateFailed || final["error"] != "model unavailable" {
			t.Fatalf("final = %v", final)
		}
	})
	t.Run("invalid composition names the path", func(t *testing.T) {
		bad := briefExample()
		bad.Root.Children[2].Action = "not-in-allowlist"
		app, _ := fullTestApp(t, WithComposer(&scriptComposer{comp: bad}))
		_, final := composeNow(t, app.Router(), "anything")
		if msg, _ := final["error"].(string); final["state"] != stateFailed || !strings.Contains(msg, "root.children[2].action") {
			t.Fatalf("final = %v", final)
		}
	})
}

func TestCompositionNotFound(t *testing.T) {
	app, _ := fullTestApp(t)
	if st, body := getComposition(t, app.Router(), context.Background(), "deadbeefdeadbeef"); st != http.StatusNotFound || body["error"] != "E_NOT_FOUND" {
		t.Fatalf("got %d %v, want 404 E_NOT_FOUND", st, body)
	}
}

func TestComposeRequestValidation(t *testing.T) {
	app, _ := fullTestApp(t)
	h := app.Router()
	for _, tc := range []struct{ name, prompt, wantCode string }{
		{"empty prompt", "", "E_BAD_PROMPT"},
		{"whitespace prompt", "   ", "E_BAD_PROMPT"},
		{"oversized prompt", strings.Repeat("a", maxPromptRunes+1), "E_BAD_PROMPT"},
		{"malformed JSON", "\x00raw{prompt: no quotes}", "E_BAD_JSON"},
		{"trailing data", "\x00raw" + `{"prompt":"hi"} {"prompt":"again"}`, "E_BAD_JSON"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if st, body := postCompose(t, h, context.Background(), tc.prompt); st != http.StatusBadRequest || body["error"] != tc.wantCode {
				t.Fatalf("got %d %v, want 400 %s", st, body, tc.wantCode)
			}
		})
	}
}

func TestCompositionStoreIsBounded(t *testing.T) {
	app, p := fullTestApp(t)
	h := app.Router()
	var first, last string
	for i := range compositionCap + 6 {
		id, final := composeNow(t, h, fmt.Sprintf("prompt %d", i))
		if final["state"] != stateReady {
			t.Fatalf("prompt %d: %v", i, final)
		}
		if i == 0 {
			first = id
		}
		last = id
	}
	if p.store.len() != compositionCap {
		t.Errorf("len=%d want %d", p.store.len(), compositionCap)
	}
	if st, _ := getComposition(t, h, context.Background(), first); st != http.StatusNotFound {
		t.Errorf("oldest status=%d want 404", st)
	}
	if st, _ := getComposition(t, h, context.Background(), last); st != http.StatusOK {
		t.Errorf("newest status=%d want 200", st)
	}
}

func TestInitServesAssetsWithCorrectContentTypes(t *testing.T) {
	app, _ := fullTestApp(t)
	srv := httptest.NewServer(app.Router())
	defer srv.Close()
	for _, path := range []string{GenuiJSURL, AdapterScriptURL, ConfigScriptURL} {
		resp, body := httpGet(t, srv.URL+path)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/javascript; charset=utf-8" {
			t.Errorf("%s: status=%d ct=%q body=%s", path, resp.StatusCode, resp.Header.Get("Content-Type"), body)
		}
	}
}

func TestFramedAssetsCarryHeaderRelaxation(t *testing.T) {
	app, _ := fullTestApp(t)
	srv := httptest.NewServer(app.Router())
	defer srv.Close()
	resp, _ := httpGet(t, srv.URL+GenuiJSURL)
	csp := resp.Header.Get("Content-Security-Policy")
	origin := strings.TrimSuffix(srv.URL, "/")
	if resp.StatusCode != http.StatusOK || !strings.Contains(csp, "connect-src 'none'") ||
		!strings.Contains(csp, "sandbox allow-scripts") || !strings.Contains(csp, "script-src "+origin) ||
		strings.Contains(csp, "'self'") || resp.Header.Get("Cross-Origin-Resource-Policy") == "" {
		t.Fatalf("unexpected headers: status=%d csp=%q corp=%q", resp.StatusCode, csp, resp.Header.Get("Cross-Origin-Resource-Policy"))
	}
}

func parseConfigScript(t *testing.T, body string) map[string]any {
	t.Helper()
	const prefix = "window.__gofastrGenuiConfig = "
	if !strings.HasPrefix(body, prefix) {
		t.Fatalf("bad config.js: %q", body)
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSuffix(strings.TrimPrefix(body, prefix), ";\n")), &out); err != nil {
		t.Fatalf("config.js JSON: %v", err)
	}
	return out
}

func toStrings(v any) []string {
	arr, _ := v.([]any)
	out := make([]string, len(arr))
	for i, x := range arr {
		out[i], _ = x.(string)
	}
	return out
}

func TestConfigScriptPublishesActions(t *testing.T) {
	app, _ := fullTestApp(t, WithActions("export", "refresh", "open"))
	srv := httptest.NewServer(app.Router())
	defer srv.Close()
	_, body := httpGet(t, srv.URL+ConfigScriptURL)
	cfg := parseConfigScript(t, body)
	if !reflect.DeepEqual(toStrings(cfg["actions"]), []string{"export", "refresh", "open"}) ||
		!reflect.DeepEqual(toStrings(cfg["registry"]), DefaultRegistry().Names()) {
		t.Fatalf("unexpected config: %v", cfg)
	}
	app2, _ := fullTestApp(t)
	srv2 := httptest.NewServer(app2.Router())
	defer srv2.Close()
	_, body2 := httpGet(t, srv2.URL+ConfigScriptURL)
	if got := toStrings(parseConfigScript(t, body2)["actions"]); !reflect.DeepEqual(got, []string{"export"}) {
		t.Errorf("default actions = %v", got)
	}
}

func TestNewPanicsOnBadConfig(t *testing.T) {
	for _, c := range []struct {
		name, want string
		opts       []Option
	}{
		{"empty action", "empty action", []Option{WithActions("export", " ")}},
		{"duplicate action", "duplicate action", []Option{WithActions("export", "export")}},
	} {
		func() {
			defer func() {
				if msg, _ := recover().(string); !strings.Contains(msg, c.want) {
					t.Errorf("%s: panic = %q, want %q", c.name, msg, c.want)
				}
			}()
			New(c.opts...)
		}()
	}
}

func TestManifestInvariants(t *testing.T) {
	_, p := fullTestApp(t)
	m := p.Manifest()
	if m.Isolation != pluginhost.IsolationSandboxOpaque || m.SandboxString() != "allow-scripts" ||
		m.Schema != SchemaVersion || m.Entry != FrameHTMLURL || m.MinHeight != "360px" ||
		m.Title != "Generative UI" || m.Validate() != nil || strings.Join(p.Capabilities(), ",") != "genui:compose,theme:read" {
		t.Fatalf("manifest/caps invariant failed: %+v %v", m, p.Capabilities())
	}
}

func TestAdapterExposesDemoSurface(t *testing.T) {
	app, _ := fullTestApp(t)
	srv := httptest.NewServer(app.Router())
	defer srv.Close()
	_, js := httpGet(t, srv.URL+AdapterScriptURL)
	for _, want := range []string{
		"window.__gofastrGenuiDemo", "compose", "lastComposition", "state",
		"__genuiReady", "__genuiState", "__genuiLastId", "__genuiRenderResult",
		"__genuiLastAction", "__genuiProbes", "composition", "composePending",
		"composeFailed", "renderResult", "uiAction", "nodeCount",
		"__genuiRegistryAgrees", "__gofastrGenuiConfig", "myGen !== gen",
		`"` + FrameHTMLURL + `"`, `"` + SchemaVersion + `"`, "TEXT_CAP",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("adapter.js missing %q", want)
		}
	}
}

// --- Anthropic composer tests ---

const validTree = `{"schemaVersion":"genui-v1","root":{"component":"Stack","props":{"gap":"md","direction":"column"},"children":[{"component":"Heading","props":{"text":"Hi","level":2}}]}}`

func fakeAPI(t *testing.T, inputs ...string) (*httptest.Server, *[]map[string]any) {
	t.Helper()
	var got []map[string]any
	i := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var decoded map[string]any
		_ = json.Unmarshal(body, &decoded)
		decoded["_apiKey"], decoded["_version"] = r.Header.Get("x-api-key"), r.Header.Get("anthropic-version")
		got = append(got, decoded)
		if i >= len(inputs) {
			t.Errorf("fake API called %d times, only %d canned", i+1, len(inputs))
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		in := inputs[i]
		i++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"content":[{"type":"tool_use","name":"` + composeToolName + `","input":` + in + `}]}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &got
}

func TestAnthropicComposerReturnsAValidatedComposition(t *testing.T) {
	srv, reqs := fakeAPI(t, validTree)
	comp, err := NewAnthropicComposer(AnthropicConfig{APIKey: "test-key", Endpoint: srv.URL}).Compose(context.Background(), "greet me", DefaultRegistry())
	if err != nil || comp.Root == nil || comp.Root.Component != "Stack" || len(*reqs) != 1 {
		t.Fatalf("comp=%+v err=%v reqs=%d", comp, err, len(*reqs))
	}
	r := (*reqs)[0]
	tc, _ := r["tool_choice"].(map[string]any)
	if r["_apiKey"] != "test-key" || r["_version"] != anthropicVersion || tc["type"] != "tool" || tc["name"] != composeToolName {
		t.Errorf("request mismatch: %v", r)
	}
}

func TestAnthropicComposerRefusesOutsideTheRegistryThenRetries(t *testing.T) {
	bad := `{"schemaVersion":"genui-v1","root":{"component":"ScriptTag","props":{"src":"https://example.com/x.js"}}}`
	srv, reqs := fakeAPI(t, bad, validTree)
	comp, err := NewAnthropicComposer(AnthropicConfig{APIKey: "k", Endpoint: srv.URL}).Compose(context.Background(), "sneak", DefaultRegistry())
	if err != nil || comp.Root.Component != "Stack" || len(*reqs) != 2 {
		t.Fatalf("comp=%+v err=%v reqs=%d", comp, err, len(*reqs))
	}
	if second := mustJSON((*reqs)[1]["messages"]); !strings.Contains(second, "ScriptTag") {
		t.Errorf("retry missing refusal: %s", second)
	}
}

func TestAnthropicComposerGivesUpRatherThanRepairing(t *testing.T) {
	bad := `{"schemaVersion":"genui-v1","root":{"component":"Marquee","props":{}}}`
	srv, _ := fakeAPI(t, bad, bad)
	if _, err := NewAnthropicComposer(AnthropicConfig{APIKey: "k", Endpoint: srv.URL}).Compose(context.Background(), "x", DefaultRegistry()); err == nil || !strings.Contains(err.Error(), "Marquee") {
		t.Fatalf("want refusal naming Marquee, got %v", err)
	}
}

func TestAnthropicComposerValidatesActionsAgainstTheHostAllowList(t *testing.T) {
	tree := `{"schemaVersion":"genui-v1","root":{"component":"Button","props":{"label":"Wipe"},"action":"wipe-database"}}`
	srv, _ := fakeAPI(t, tree, tree)
	if _, err := NewAnthropicComposer(AnthropicConfig{APIKey: "k", Endpoint: srv.URL}).Compose(context.Background(), "delete", DefaultRegistry()); err == nil {
		t.Fatal("disallowed action must be refused")
	}
	srv2, _ := fakeAPI(t, tree)
	ctx := WithActionsContext(context.Background(), []string{"wipe-database"})
	if _, err := NewAnthropicComposer(AnthropicConfig{APIKey: "k", Endpoint: srv2.URL}).Compose(ctx, "delete", DefaultRegistry()); err != nil {
		t.Fatalf("allow-listed action failed: %v", err)
	}
}

func TestAnthropicComposerNeedsAKey(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	if _, err := NewAnthropicComposer(AnthropicConfig{Endpoint: "http://127.0.0.1:1"}).Compose(context.Background(), "x", DefaultRegistry()); err == nil || !strings.Contains(err.Error(), "API key") {
		t.Fatalf("want missing-key error, got %v", err)
	}
}

func TestAnthropicComposerDoesNotLeakTheBodyOnAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"type":"authentication_error","message":"key sk-ant-SECRET is invalid"}}`))
	}))
	defer srv.Close()
	_, err := NewAnthropicComposer(AnthropicConfig{APIKey: "sk-ant-SECRET", Endpoint: srv.URL}).Compose(context.Background(), "x", DefaultRegistry())
	if err == nil || strings.Contains(err.Error(), "SECRET") || !strings.Contains(err.Error(), "authentication_error") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestSystemPromptStatesEveryRegistryComponent(t *testing.T) {
	p := systemPrompt(DefaultRegistry())
	for _, name := range DefaultRegistry().Names() {
		if !strings.Contains(p, name) {
			t.Errorf("system prompt missing %q", name)
		}
	}
	if !strings.Contains(p, "cannot write HTML") {
		t.Error("prompt missing boundary")
	}
}
