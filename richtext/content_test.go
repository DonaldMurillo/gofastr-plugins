package richtext

import (
	"bytes"
	"encoding/json"
	"flag"
	"math/rand/v2"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/DonaldMurillo/gofastr/core/content"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/core/router"
	"github.com/DonaldMurillo/gofastr/core/schema"
	"github.com/DonaldMurillo/gofastr/framework/contentui"
	"github.com/DonaldMurillo/gofastr/framework/entityui"
	"github.com/DonaldMurillo/gofastr/framework/headless"
)

func drawn(contentui.Context) (render.HTML, error) { return "drawn", nil }

func shopSet(without ...string) *contentui.Set {
	return contentui.New(contentui.Config{
		Without: without,
		Blocks: []contentui.Block{
			{Name: "product_card", Render: drawn, Fields: []schema.Field{
				{Name: "sku", Type: schema.String, Required: true}, {Name: "size", Type: schema.Enum, Values: []string{"s", "l"}},
				{Name: "count", Type: schema.Int}, {Name: "on_sale", Type: schema.Bool}, {Name: "extra", Type: schema.JSON},
			}},
			{Name: "lead", Text: true, Render: drawn},
			{Name: "panel", Blocks: true, Render: drawn, Fields: []schema.Field{{Name: "tone", Type: schema.String}}},
			{Name: "faq", Text: true, Blocks: true, Render: drawn},
		},
		Marks: []contentui.Mark{{Name: "term", Fields: []schema.Field{{Name: "id", Type: schema.String, Required: true}}, Render: drawn}},
	})
}

// maker makes random articles that shopSet allows.
type maker struct{ *rand.Rand }

func pick[T any](m maker, from ...T) T { return from[m.IntN(len(from))] }

func (m maker) text() []content.Span {
	var out []content.Span
	for range m.IntN(4) {
		span := content.Span{Text: pick(m, "a", " ", "  ", "b c", "\n", "*x*", "<b>&amp;", "\u00a0", "é", "שלום", "\\", "- ")}
		for m.IntN(3) == 0 {
			mark := content.Mark{Type: pick(m, content.Link, content.Bold, content.Italic, content.Underline, content.Strike, content.Highlight, content.Subscript, content.Superscript, content.InlineCode, "term")}
			switch mark.Type {
			case content.Link:
				mark.Props = map[string]any{"href": pick(m, "/a", "https://x.y/?a=b&c=(d)", "#q", "mailto:a@b.c")}
			case "term":
				mark.Props = map[string]any{"id": "t1"}
			}
			span.Marks = append(span.Marks, mark)
		}
		out = append(out, span)
	}
	return out
}

func (m maker) blocks(depth int, prose bool) []content.Block {
	var out []content.Block
	for range m.IntN(4) {
		out = append(out, m.block(depth, prose))
	}
	return out
}

func (m maker) block(depth int, prose bool) content.Block {
	kinds := []string{content.Paragraph, content.Paragraph, content.Heading, content.Code, content.Divider, content.Image}
	if depth < 3 {
		kinds = append(kinds, content.List, content.List, content.Quote, content.Table)
	}
	if !prose {
		kinds = append(kinds, "product_card", "lead")
		if depth < 3 {
			kinds = append(kinds, content.Callout, content.Toggle, content.Columns, "panel", "faq")
		}
	}
	b := content.Block{Type: pick(m, kinds...), Props: map[string]any{}}
	maybe := func(name string, v any) {
		if m.IntN(2) == 0 {
			b.Props[name] = v
		}
	}
	inner := func(kind string, props map[string]any, prose bool) content.Block {
		return content.Block{Type: kind, Props: props, Blocks: m.blocks(depth+1, prose)}
	}
	switch b.Type {
	case content.Paragraph:
		maybe("align", pick(m, "center", "justify"))
		b.Text = m.text()
	case content.Heading:
		b.Props["level"] = float64(1 + m.IntN(6))
		b.Text = m.text()
	case content.Code:
		maybe("language", pick(m, "go", "brainfuck"))
		maybe("meta", "{1,3}")
		b.Text = []content.Span{{Text: pick(m, "a := 1\n\n\tb()", "", " x ")}}
	case content.Image:
		b.Props["src"] = pick(m, "/i.png", "https://x.y/i.webp")
		maybe("alt", `A "cup"`)
		maybe("title", "t")
		maybe("width", float64(320))
		maybe("height", float64(200))
		maybe("href", "/cups")
		b.Text = m.text()
	case content.List:
		style := pick(m, "bullet", "number", "check")
		b.Props["style"] = style
		if style == "number" {
			maybe("start", float64(4))
		}
		for range 1 + m.IntN(3) {
			item := inner(content.ListItem, map[string]any{}, true)
			if style == "check" && m.IntN(2) == 0 {
				item.Props["checked"] = true
			}
			b.Blocks = append(b.Blocks, item)
		}
	case content.Table:
		for range 1 + m.IntN(3) {
			row := content.Block{Type: content.TableRow}
			for range 2 {
				cell := inner(content.TableCell, map[string]any{"header": m.IntN(2) == 0}, true)
				if m.IntN(3) == 0 {
					cell.Props["align"] = "right"
				}
				row.Blocks = append(row.Blocks, cell)
			}
			b.Blocks = append(b.Blocks, row)
		}
	case content.Quote:
		b.Blocks = m.blocks(depth+1, true)
	case content.Callout:
		maybe("variant", pick(m, "success", "warning", "danger", "neutral"))
		maybe("title", "Mind this")
		b.Blocks = m.blocks(depth+1, false)
		// gofastr v0.111.0+ contentui.Set.Check requires a callout to carry
		// either a non-empty title or non-empty child blocks.
		if b.Props["title"] == nil && (content.Document{Blocks: b.Blocks}).Normalize().Empty() {
			b.Props["title"] = "Mind this"
		}
	case content.Toggle:
		b.Props["summary"] = pick(m, "More", "a  b")
		maybe("open", true)
		b.Blocks = m.blocks(depth+1, false)
	case content.Columns:
		for range 2 + m.IntN(2) {
			b.Blocks = append(b.Blocks, inner(content.Column, nil, false))
		}
	case "product_card":
		b.Props["sku"] = "mug-01"
		maybe("size", "l")
		maybe("count", float64(3))
		maybe("on_sale", m.IntN(2) == 0)
		maybe("extra", map[string]any{"a": []any{float64(1), "b"}})
	case "lead":
		b.Text = m.text()
	case "panel":
		maybe("tone", "calm")
		b.Blocks = m.blocks(depth+1, false)
	case "faq":
		b.Text = m.text()
		b.Blocks = m.blocks(depth+1, false)
	}
	return b
}

func TestContentFormatKeepsEveryArticle(t *testing.T) {
	set := shopSet()
	f := ContentFormat(set)
	m := maker{rand.New(rand.NewPCG(1, 2))}
	seen := map[string]bool{}
	for range 3000 {
		d := content.Document{Blocks: m.blocks(0, false)}.Normalize()
		if err := set.Check(d); err != nil {
			t.Fatalf("the test made an article the set refuses: %v", err)
		}
		data, err := content.Open(f, d)
		if err != nil {
			raw, _ := d.Marshal()
			t.Fatalf("%v\n%s", err, raw)
		}
		for _, node := range regexp.MustCompile(`"type":"([^"]+)"`).FindAllStringSubmatch(string(data), -1) {
			seen[node[1]] = true
		}
	}
	for _, want := range strings.Fields("paragraph heading code_block divider image bullet_list ordered_list task_list list_item task_item blockquote table table_row table_cell table_header callout toggle toggle_summary content columns column hard_break own_text app:product_card app:lead app:panel app:faq app:term link strong em underline strike highlight subscript superscript code") {
		if !seen[want] {
			t.Errorf("no article had a %s", want)
		}
	}
}

func TestContentFormatRefusesWhatTheEditorWouldDrop(t *testing.T) {
	word := []content.Span{{Text: "x"}}
	for name, c := range map[string]struct {
		set   *contentui.Set
		block content.Block
	}{
		"a block the set leaves out":    {shopSet(content.Table), content.Block{Type: content.Table, Blocks: []content.Block{{Type: content.TableRow, Blocks: []content.Block{{Type: content.TableCell}}}}}},
		"a part the set leaves out":     {shopSet(content.TableRow), content.Block{Type: content.Table}},
		"a mark the set leaves out":     {shopSet(content.Highlight), content.Block{Type: content.Paragraph, Text: []content.Span{{Text: "x", Marks: []content.Mark{{Type: content.Highlight}}}}}},
		"a block no code draws":         {shopSet(), content.Block{Type: "old_block"}},
		"a property that is gone":       {shopSet(), content.Block{Type: "product_card", Props: map[string]any{"sku": "a", "gone": 1.0}}},
		"text where the block has none": {shopSet(), content.Block{Type: "panel", Text: word}},
		"blocks where it has none":      {shopSet(), content.Block{Type: "lead", Blocks: []content.Block{{Type: content.Paragraph, Text: word}}}},
	} {
		if data, err := content.Open(ContentFormat(c.set), content.Document{Blocks: []content.Block{c.block}}); err == nil {
			t.Errorf("%s: opened as %s", name, data)
		}
	}
	for name, data := range map[string]string{
		"marked summary":  `{"type":"doc","content":[{"type":"toggle","content":[{"type":"toggle_summary","content":[{"type":"text","text":"a","marks":[{"type":"strong"}]}]},{"type":"content","content":[{"type":"paragraph"}]}]}]}`,
		"missing summary": `{"type":"doc","content":[{"type":"toggle","content":[{"type":"content"}]}]}`,
		"missing text":    `{"type":"doc","content":[{"type":"app:faq","content":[{"type":"paragraph"}]}]}`,
	} {
		if d, err := ContentFormat(shopSet()).Decode([]byte(data)); err == nil {
			t.Errorf("%s: read as %v", name, d)
		}
	}
}

var update = flag.Bool("update", false, "rewrite article-cases.json")

// TestArticleCasesAreCurrent keeps article-cases.json, which the editor's own
// tests open (js/test/content.test.ts), what this package writes.
func TestArticleCasesAreCurrent(t *testing.T) {
	set := shopSet()
	m := maker{rand.New(rand.NewPCG(3, 4))}
	cases := struct {
		Catalog contentui.Catalog `json:"catalog"`
		Docs    []json.RawMessage `json:"docs"`
	}{Catalog: set.Catalog()}
	for len(cases.Docs) < 80 {
		d := content.Document{Blocks: m.blocks(0, false)}
		if d.Normalize().Empty() {
			continue
		}
		data, err := content.Open(ContentFormat(set), d)
		if err != nil {
			t.Fatal(err)
		}
		cases.Docs = append(cases.Docs, data)
	}
	want, err := json.MarshalIndent(cases, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	var tight bytes.Buffer
	if err := json.Compact(&tight, want); err != nil {
		t.Fatal(err)
	}
	want = append(bytes.ReplaceAll(tight.Bytes(), []byte(`{"type":"doc"`), []byte("\n"+`{"type":"doc"`)), '\n')
	if *update {
		if err := os.WriteFile("article-cases.json", want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := os.ReadFile("article-cases.json"); !bytes.Equal(got, want) {
		t.Fatal("article-cases.json is out of date: go test ./richtext -run TestArticleCasesAreCurrent -update, then npm test in richtext/js")
	}
}

func attr(t *testing.T, page, name string) string {
	t.Helper()
	m := regexp.MustCompile(regexp.QuoteMeta(name) + `="([^"]*)"`).FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no %s in %s", name, page)
	}
	return strings.NewReplacer("&#34;", `"`, "&quot;", `"`, "&lt;", "<", "&gt;", ">", "&#39;", "'", "&amp;", "&").Replace(m[1])
}

func TestFieldDrawsTheEditorAndTheArticle(t *testing.T) {
	stored, err := content.Document{Blocks: []content.Block{{Type: content.Paragraph, Text: []content.Span{{Text: `Say "hi" <now>`}}}}}.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	input := func(p *Plugin, value string) string {
		return string(p.Field(shopSet()).Kind().Input(entityui.InputContext{
			Ctx: t.Context(), Name: "body", Label: "Article", Help: "Write it here", Value: value,
			Control: headless.FieldControl{ID: "f-body", DescribedBy: "f-body-hint"},
		}))
	}
	page := input(New(), string(stored))
	var init struct {
		Type, Label string
		Doc         struct{ Content []map[string]any }
		Catalog     contentui.Catalog
	}
	if err := json.Unmarshal([]byte(attr(t, page, "data-fui-plugin-doc")), &init); err != nil {
		t.Fatal(err)
	}
	if init.Type != "richtext-content" || init.Label != "Article" || len(init.Doc.Content) != 1 || len(init.Catalog.Blocks) != len(shopSet().Catalog().Blocks) {
		t.Errorf("the editor is sent %+v", init)
	}
	for _, want := range []string{`for="f-body"`, `id="f-body"`, "Write it here", `data-richtext-for="body"`, `<p>Say &#34;hi&#34; &lt;now&gt;</p>`} {
		if !strings.Contains(page, want) && !strings.Contains(strings.ReplaceAll(page, "&quot;", "&#34;"), want) {
			t.Errorf("no %s in %s", want, page)
		}
	}
	// With no script at all the form still sends the article it was given.
	hidden := regexp.MustCompile(`<input type="hidden" name="body" value="[^"]*">`).FindString(page)
	d, err := ContentFormat(shopSet()).Decode([]byte(attr(t, hidden, "value")))
	if back, _ := d.Marshal(); err != nil || !bytes.Equal(back, stored) {
		t.Errorf("the input holds %s (%v), want %s", back, err, stored)
	}

	if caps := attr(t, page, "data-fui-plugin-capabilities"); strings.Contains(caps, "upload:images") {
		t.Errorf("uploads are offered with no upload handler: %s", caps)
	}
	if caps := attr(t, input(New(WithUploadHandler(New().memUpload)), ""), "data-fui-plugin-capabilities"); !strings.Contains(caps, "upload:images") {
		t.Errorf("uploads are not offered: %s", caps)
	}
	if page := input(New(), `{"version":1,"blocks":[{"type":"old_block"}]}`); strings.Contains(page, `name="body"`) {
		t.Error("an article the editor cannot hold got an input that would replace it")
	}
}

func TestFrameIsOneCachedDocument(t *testing.T) {
	rt := router.New()
	frame := composeFrame()
	registerAssets(rt, false)
	get := func(url string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		rt.ServeHTTP(w, httptest.NewRequest("GET", url, nil))
		return w
	}
	w := get(frame.url)
	if w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("%s: %d, Cache-Control %q", frame.url, w.Code, w.Header().Get("Cache-Control"))
	}
	if regexp.MustCompile(`<script[^>]+src=|<link`).Match(w.Body.Bytes()) {
		t.Error("the frame still loads other files")
	}
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "'sha256-") {
		t.Errorf("the frame's script has no hash in %q", w.Header().Get("Content-Security-Policy"))
	}
	if broker := get(BrokerScriptURL).Body.String(); !strings.Contains(broker, `"`+frame.url+`"`) || strings.Contains(broker, `"`+EditorHTMLURL+`"`) {
		t.Error("the page's script does not open the cached frame")
	}
	if notices := get(RoutePrefix + "/" + licensesFile).Body.String(); !strings.Contains(notices, "prosemirror-view") || !strings.Contains(notices, "markdown-it") {
		t.Error("the licence notices are not served")
	}

	rtTrusted := router.New()
	registerAssets(rtTrusted, true)
	for _, u := range []string{frame.inlineJSURL, frame.scopedCSSURL} {
		rec := httptest.NewRecorder()
		rtTrusted.ServeHTTP(rec, httptest.NewRequest("GET", u, nil))
		if rec.Code != 200 || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
			t.Errorf("%s: %d, Cache-Control %q", u, rec.Code, rec.Header().Get("Cache-Control"))
		}
	}
}

func TestCatalogNamesAreTheEditors(t *testing.T) {
	// content.ts spells the prefix too.
	src, err := os.ReadFile("js/src/content.ts")
	if err != nil || !bytes.Contains(src, []byte(`export const OWN = "`+own+`";`)) {
		t.Errorf("js/src/content.ts does not have the prefix %q (%v)", own, err)
	}
	if got := New().Capabilities(); !slices.Equal(got, DefaultCapabilities()) || !reflect.DeepEqual(got, New().Capabilities()) {
		t.Errorf("Field changed the plugin's capabilities to %v", got)
	}
}
