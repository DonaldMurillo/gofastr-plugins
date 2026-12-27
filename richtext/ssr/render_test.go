package ssr

import (
	"encoding/json"
	"os"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/DonaldMurillo/gofastr/core/render"
)

func mustContain(t *testing.T, out render.HTML, needles ...string) {
	t.Helper()
	for _, needle := range needles {
		if !strings.Contains(string(out), needle) {
			t.Errorf("missing %q\n--- got ---\n%s", needle, out)
		}
	}
}

func mustNotContain(t *testing.T, out render.HTML, needles ...string) {
	t.Helper()
	for _, needle := range needles {
		if strings.Contains(string(out), needle) {
			t.Errorf("unexpected %q\n--- got ---\n%s", needle, out)
		}
	}
}

func toAny(xs []map[string]any) []any {
	out := make([]any, len(xs))
	for i, x := range xs {
		out[i] = x
	}
	return out
}

func text(t string, marks ...map[string]any) map[string]any {
	n := map[string]any{"type": "text", "text": t}
	if len(marks) > 0 {
		n["marks"] = toAny(marks)
	}
	return n
}

func node(typ string, attrs map[string]any, content ...map[string]any) map[string]any {
	n := map[string]any{"type": typ}
	if attrs != nil {
		n["attrs"] = attrs
	}
	if len(content) > 0 {
		n["content"] = toAny(content)
	}
	return n
}

func doc(blocks ...map[string]any) map[string]any {
	return map[string]any{"type": "doc", "content": toAny(blocks)}
}

func TestRenderFullDoc(t *testing.T) {
	p := func(txt string) map[string]any { return node("paragraph", nil, text(txt)) }
	out := Render(doc(
		node("heading", map[string]any{"level": 2}, p("Title")),
		node("paragraph", nil, text("A paragraph with "), text("bold", map[string]any{"type": "strong"}),
			text(" and "), text("link", map[string]any{"type": "link", "attrs": map[string]any{"href": "https://example.com"}}), text(".")),
		node("blockquote", nil, p("quoted")),
		node("code_block", map[string]any{"language": "go"}, text("func main() {}")),
		node("divider", nil),
		node("bullet_list", nil, node("list_item", nil, p("one")), node("list_item", nil, p("two"))),
		node("ordered_list", map[string]any{"start": 3}, node("list_item", nil, p("three"))),
		node("task_list", nil, node("task_item", map[string]any{"checked": true}, p("done")), node("task_item", map[string]any{"checked": false}, p("todo"))),
		node("callout", map[string]any{"variant": "warn", "icon": "⚠"}, p("careful")),
		node("toggle", map[string]any{"open": true}, node("toggle_summary", nil, text("summary line")), node("content", nil, p("body"))),
		node("columns", map[string]any{"count": 2}, node("column", nil, p("left")), node("column", nil, p("right"))),
		node("image", map[string]any{"src": "https://example.com/a.png", "alt": "pic", "title": "T", "width": 100}),
		node("table", nil,
			node("table_row", nil, node("table_header", map[string]any{"colspan": 2}, p("H"))),
			node("table_row", nil, node("table_cell", nil, p("c1")), node("table_cell", nil, p("c2")))),
	))
	mustContain(t, out,
		`data-cui-comp="richtext-read"`, "<h2>Title</h2>", "<strong>bold</strong>",
		`<a href="https://example.com" rel="noopener noreferrer" target="_blank">link</a>`,
		"<blockquote>", `<pre><code class="language-go"><span class="hl-keyword">func</span> <span class="hl-function">main</span>() {}</code></pre>`,
		"<hr", "<ul>", "<li>one</li>", `<ol start="3">`, `class="richtext-task-list"`,
		`aria-checked="true" checked="" disabled="" type="checkbox"`,
		`class="richtext-callout richtext-callout--warn" data-variant="warn"`,
		`<details class="richtext-toggle" open="">`, "<summary ", "summary line", "body",
		`class="richtext-columns" data-count="2"`, `<img alt="pic" src="https://example.com/a.png" title="T" width="100">`,
		`<table class="richtext-table">`, "<thead>", `<th colspan="2">H</th>`, "<tbody>", "<td>c1</td>", "<td>c2</td>",
	)
}

func TestRenderEscapesText(t *testing.T) {
	out := Render(doc(node("paragraph", nil, text("<script>alert(1)</script> & \"quotes\" 'apos'"))))
	mustNotContain(t, out, "<script>")
	mustContain(t, out, "&lt;script&gt;alert(1)&lt;/script&gt;", "&amp;", "&quot;", "&#39;")
}

func TestRenderEscapesImageAttrs(t *testing.T) {
	out := Render(doc(node("image", map[string]any{"src": "https://e.com/x.png", "alt": `"><img src=x onerror=alert(1)>`, "title": `"break"`})))
	mustContain(t, out, "&lt;img src=x onerror=alert(1)&gt;", "&quot;break&quot;")
	if c := strings.Count(string(out), "<img"); c != 1 {
		t.Errorf("expected 1 <img>, got %d", c)
	}
}

func TestRenderDropsJavascriptHref(t *testing.T) {
	out := Render(doc(node("paragraph", nil,
		text("safe", map[string]any{"type": "link", "attrs": map[string]any{"href": "javascript:alert(1)"}}),
		text("ok", map[string]any{"type": "link", "attrs": map[string]any{"href": "https://good.example.com"}}),
	)))
	mustNotContain(t, out, "javascript:")
	mustContain(t, out, "safe", `<a href="https://good.example.com`)
}

func TestRenderDropsOtherSchemes(t *testing.T) {
	for _, scheme := range []string{"data:text/html,<x>", "vbscript:foo", "file:///etc/passwd"} {
		mustNotContain(t, Render(doc(node("image", map[string]any{"src": scheme}))), "<img")
	}
}

func TestRenderAllowsRelativeHref(t *testing.T) {
	for _, href := range []string{"/path", "#frag", "?q=1", "page.html", "mailto:a@b.com"} {
		out := Render(doc(node("paragraph", nil, text("x", map[string]any{"type": "link", "attrs": map[string]any{"href": href}}))))
		mustContain(t, out, `href="`+strings.SplitN(href, ":", 2)[0])
	}
}

func TestRenderUnknownNodePassthrough(t *testing.T) {
	out := Render(doc(node("future_block", nil, node("paragraph", nil, text("from a newer schema"))), node("paragraph", nil, text("after"))))
	mustContain(t, out, "from a newer schema", "after")
	mustNotContain(t, out, "future_block")
}

func TestRenderUnknownMarkIgnored(t *testing.T) {
	mustContain(t, Render(doc(node("paragraph", nil, text("kept", map[string]any{"type": "sparkle", "attrs": map[string]any{"x": 1}})))), "kept")
}

func TestRenderColorSlots(t *testing.T) {
	out := Render(doc(node("paragraph", nil,
		text("blue", map[string]any{"type": "textColor", "attrs": map[string]any{"color": "blue"}}),
		text("hl", map[string]any{"type": "bgColor", "attrs": map[string]any{"color": "yellow"}}),
		text("bad", map[string]any{"type": "textColor", "attrs": map[string]any{"color": "#ff0000"}}),
	)))
	mustContain(t, out, `style="color:var(--richtext-fg-blue,var(--color-primary))"`,
		`style="background-color:var(--richtext-bg-yellow,var(--color-warning));color:var(--richtext-bg-ink,#1b1f24)"`, "bad")
	mustNotContain(t, out, "#ff0000", "--richtext-fg-#")
}

func TestRenderMarkOrdering(t *testing.T) {
	s := string(Render(doc(node("paragraph", nil, text("x",
		map[string]any{"type": "textColor", "attrs": map[string]any{"color": "red"}},
		map[string]any{"type": "code"}, map[string]any{"type": "strong"},
		map[string]any{"type": "link", "attrs": map[string]any{"href": "https://x.example.com"}},
	)))))
	a, st, co, sp := strings.Index(s, "<a "), strings.Index(s, "<strong>"), strings.Index(s, "<code>"), strings.Index(s, "<span style=")
	if !(a < st && st < co && co < sp) {
		t.Errorf("wrong nesting: %d %d %d %d\n%s", a, st, co, sp, s)
	}
}

func TestRenderCodeBlockEscapes(t *testing.T) {
	mustContain(t, Render(doc(node("code_block", map[string]any{"language": "<x>"}, text("a < b & c")))), `class="language-x"`, "a &lt; b &amp; c")
}

func TestRenderTableNoHeader(t *testing.T) {
	out := Render(doc(node("table", nil, node("table_row", nil,
		node("table_cell", map[string]any{"colwidth": []any{float64(100), float64(200)}}, node("paragraph", nil, text("c")))))))
	mustNotContain(t, out, "<thead>")
	mustContain(t, out, "<tbody>", `data-colwidth="100,200"`, ">c</td>")
}

func TestRenderJSON(t *testing.T) {
	out, err := RenderJSON(`{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"hi"}]}]}`)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	mustContain(t, out, "<p>hi</p>")
}

func TestRenderJSONBadInput(t *testing.T) {
	if _, err := RenderJSON("{not json"); err == nil {
		t.Fatal("expected error")
	}
}

func TestRenderEmptyDoc(t *testing.T) {
	mustContain(t, Render(map[string]any{"type": "doc", "content": []any{}}), `class="richtext-read"`, "data-cui-comp")
}

func TestRenderDeterministic(t *testing.T) {
	d := doc(node("paragraph", nil, text("b", map[string]any{"type": "strong"}), text("a", map[string]any{"type": "link", "attrs": map[string]any{"href": "/x", "title": "t"}})))
	if a, b := string(Render(d)), string(Render(d)); a != b {
		t.Fatalf("non-deterministic:\n%s\n!=\n%s", a, b)
	}
}

func TestRenderCalloutDefaultVariant(t *testing.T) {
	mustContain(t, Render(doc(node("callout", nil, node("paragraph", nil, text("x"))))), "richtext-callout--info", `data-variant="info"`)
}

// --- Syntax highlighting & parity tests ---

func tok(code, lang string) [][2]string {
	out := [][2]string{}
	for _, t := range highlightCode(code, lang) {
		out = append(out, [2]string{code[t.From:t.To], string(t.Type)})
	}
	return out
}

func eqTokens(t *testing.T, got, want [][2]string) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestHighlightGoParity(t *testing.T) {
	eqTokens(t, tok(`func main() { print("hi") } // x`, "go"), [][2]string{{"func", "keyword"}, {"main", "function"}, {"print", "function"}, {`"hi"`, "string"}, {"// x", "comment"}})
}

func TestHighlightJavaScriptParity(t *testing.T) {
	eqTokens(t, tok(`const x = 1 // c`, "javascript"), [][2]string{{"const", "keyword"}, {"1", "number"}, {"// c", "comment"}})
}

func TestHighlightPythonHashComment(t *testing.T) {
	eqTokens(t, tok(`def f(): # c`, "python"), [][2]string{{"def", "keyword"}, {"f", "function"}, {"# c", "comment"}})
}

func TestHighlightNumbersAndStrings(t *testing.T) {
	eqTokens(t, tok(`0xFF 3.14 "a\"b" 'c'`, "javascript"), [][2]string{{"0xFF", "number"}, {"3.14", "number"}, {`"a\"b"`, "string"}, {`'c'`, "string"}})
}

func TestHighlightKeywordWholeWordOnly(t *testing.T) {
	if got := tok(`constant`, "javascript"); len(got) != 0 {
		t.Fatalf("expected no tokens, got %v", got)
	}
}

func TestHighlightBlockCommentSpansLines(t *testing.T) {
	eqTokens(t, tok("a /* one\ntwo */ b", "javascript"), [][2]string{{"/* one\ntwo */", "comment"}})
}

func TestHighlightAliases(t *testing.T) {
	pairs := map[string]string{
		"js": "javascript", "jsx": "javascript", "mjs": "javascript", "node": "javascript",
		"ts": "typescript", "tsx": "typescript", "py": "python", "py3": "python", "rs": "rust",
		"sh": "bash", "shell": "bash", "zsh": "bash", "console": "bash",
		"golang": "go", "yml": "json", "htm": "html", "md": "markdown",
	}
	for alias, canon := range pairs {
		if got := normalizeLang(alias); got != canon {
			t.Errorf("normalizeLang(%q) = %q, want %q", alias, got, canon)
		}
	}
	if len(pairs) != len(hlAliases) {
		t.Errorf("alias count drift: %d vs %d", len(pairs), len(hlAliases))
	}
}

var cssCommentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)

func readCSSNoComments(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return cssCommentRe.ReplaceAllString(string(b), "")
}

func TestHighlightCSSTokensParity(t *testing.T) {
	re := regexp.MustCompile(`--richtext-hl-([a-z]+):\s*([^;]+);`)
	extract := func(path string) map[string]string {
		m := map[string]string{}
		for _, mt := range re.FindAllStringSubmatch(readCSSNoComments(t, path), -1) {
			m[mt[1]] = strings.TrimSpace(mt[2])
		}
		return m
	}
	editor, readView := extract("../js/frame/editor.css"), extract("style.go")
	if len(editor) == 0 || !reflect.DeepEqual(editor, readView) {
		t.Errorf("--richtext-hl-* mismatch: editor=%v style=%v", editor, readView)
	}
}

func TestHighlightCSSRuleParity(t *testing.T) {
	re := regexp.MustCompile(`\.hl-([a-z]+)\s*\{([^}]*)\}`)
	extract := func(path string) map[string]string {
		m := map[string]string{}
		for _, mt := range re.FindAllStringSubmatch(readCSSNoComments(t, path), -1) {
			var decls []string
			for _, d := range strings.Split(mt[2], ";") {
				if d = strings.Join(strings.Fields(d), ""); d != "" {
					decls = append(decls, d)
				}
			}
			sort.Strings(decls)
			m[mt[1]] = strings.Join(decls, ";")
		}
		return m
	}
	editor, readView := extract("../js/frame/editor.css"), extract("style.go")
	if len(editor) == 0 || !reflect.DeepEqual(editor, readView) {
		t.Errorf(".hl-* rules mismatch: editor=%v style=%v", editor, readView)
	}
}

func TestHighlightParityFixture(t *testing.T) {
	raw, err := os.ReadFile("../highlight-cases.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fixture struct {
		Cases []struct {
			Code   string      `json:"code"`
			Lang   string      `json:"lang"`
			Tokens [][2]string `json:"tokens"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil || len(fixture.Cases) == 0 {
		t.Fatalf("parse fixture: err=%v len=%d", err, len(fixture.Cases))
	}
	for _, c := range fixture.Cases {
		want := c.Tokens
		if len(want) == 0 {
			want = [][2]string{}
		}
		if got := tok(c.Code, c.Lang); !reflect.DeepEqual(got, want) {
			t.Errorf("%s %q: got %v, want %v", c.Lang, c.Code, got, want)
		}
	}
}

func TestHighlightLanguageSetParity(t *testing.T) {
	raw, err := os.ReadFile("../highlight-cases.json")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	var fixture struct {
		Languages []string `json:"languages"`
		Cases     []struct {
			Lang string `json:"lang"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil || len(fixture.Languages) == 0 {
		t.Fatalf("parse fixture: err=%v len=%d", err, len(fixture.Languages))
	}
	got := make([]string, 0, len(hlLangs))
	for k := range hlLangs {
		got = append(got, k)
	}
	want := slices.Clone(fixture.Languages)
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("hlLangs=%v != fixture=%v", got, want)
	}
	covered := map[string]bool{}
	for _, c := range fixture.Cases {
		covered[c.Lang] = true
	}
	for _, lang := range fixture.Languages {
		if !covered[lang] {
			t.Errorf("language %q has no case row", lang)
		}
	}
}

func TestHighlightUnknownLangNil(t *testing.T) {
	if highlightCode(`anything "here" // 1`, "brainfuck") != nil || highlightCode(`x`, "") != nil {
		t.Fatal("unknown/empty lang should yield nil")
	}
}

func TestRenderCodeBlockHighlighted(t *testing.T) {
	mustContain(t, Render(doc(node("code_block", map[string]any{"language": "go"}, text(`func f() { return "x" }`)))),
		`<pre><code class="language-go">`, `<span class="hl-keyword">func</span>`, `<span class="hl-function">f</span>`, `<span class="hl-string">&quot;x&quot;</span>`)
}

func TestRenderCodeBlockHighlightEscapesDefaultText(t *testing.T) {
	out := Render(doc(node("code_block", map[string]any{"language": "go"}, text(`return a < b && c > d`))))
	mustContain(t, out, `<span class="hl-keyword">return</span>`, "&lt;", "&amp;", "&gt;")
	mustNotContain(t, out, "a < b", "c > d")
}

func TestRenderCodeBlockUnknownLangPlain(t *testing.T) {
	out := Render(doc(node("code_block", map[string]any{"language": "<x>"}, text("a < b & c"))))
	mustContain(t, out, `class="language-x"`, "a &lt; b &amp; c")
	mustNotContain(t, out, `<span class="hl-`)
}
