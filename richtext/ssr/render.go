package ssr

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/DonaldMurillo/gofastr/core/render"
)

// Render turns a canonical ProseMirror doc into design-token HTML for the no-JS read view.
func Render(doc map[string]any) render.HTML {
	return readStyle.WrapHTML(render.Tag("div", map[string]string{"class": "richtext-read"}, renderBlocks(contentOf(doc))...))
}

// RenderJSON parses raw JSON and delegates to Render.
func RenderJSON(docJSON string) (render.HTML, error) {
	var doc map[string]any
	if err := json.Unmarshal([]byte(docJSON), &doc); err != nil {
		return "", fmt.Errorf("ssr: invalid doc JSON: %w", err)
	}
	return Render(doc), nil
}

func renderBlocks(nodes []any) []render.HTML {
	out := make([]render.HTML, 0, len(nodes))
	for _, n := range nodes {
		node, ok := n.(map[string]any)
		if !ok {
			continue
		}
		if nodeType(node) == "text" {
			out = append(out, renderMarks(textOf(node), marksOf(node)))
		} else if h, ok := renderBlock(node); ok {
			out = append(out, h)
		}
	}
	return out
}

func renderBlock(node map[string]any) (render.HTML, bool) {
	switch nodeType(node) {
	case "paragraph":
		return render.Tag("p", alignAttrs(node), renderInline(contentOf(node))), true
	case "heading":
		return render.Tag("h"+strconv.Itoa(max(1, min(6, attrInt(node, "level", 1)))), alignAttrs(node), renderInline(contentOf(node))), true
	case "blockquote":
		return render.Tag("blockquote", nil, renderBlocks(contentOf(node))...), true
	case "code_block":
		return renderCodeBlock(node), true
	case "divider":
		return render.VoidTag("hr", nil), true
	case "bullet_list":
		return render.Tag("ul", nil, renderFiltered(contentOf(node), "list_item", func(n map[string]any) render.HTML {
			return render.Tag("li", nil, renderUnwrapped(n))
		})...), true
	case "ordered_list":
		attrs := map[string]string{}
		if start := attrInt(node, "start", 1); start != 1 {
			attrs["start"] = strconv.Itoa(start)
		}
		return render.Tag("ol", attrs, renderFiltered(contentOf(node), "list_item", func(n map[string]any) render.HTML {
			return render.Tag("li", nil, renderUnwrapped(n))
		})...), true
	case "list_item":
		return render.Tag("li", nil, renderUnwrapped(node)), true
	case "task_list":
		return render.Tag("ul", map[string]string{"class": "richtext-task-list"}, renderFiltered(contentOf(node), "task_item", renderTaskItem)...), true
	case "task_item":
		return renderTaskItem(node), true
	case "callout":
		return renderCallout(node), true
	case "toggle":
		return renderToggle(node), true
	case "toggle_summary":
		return render.Tag("div", nil, renderInline(contentOf(node))), true
	case "content":
		return render.Join(renderBlocks(contentOf(node))...), true
	case "columns":
		return renderColumns(node), true
	case "column":
		return render.Tag("div", map[string]string{"class": "richtext-column"}, renderBlocks(contentOf(node))...), true
	case "image":
		return renderImage(node)
	case "table":
		return renderTable(node), true
	default:
		if kids := contentOf(node); len(kids) > 0 {
			return render.Join(renderBlocks(kids)...), true
		}
		return "", false
	}
}

func renderFiltered(items []any, wantType string, fn func(map[string]any) render.HTML) []render.HTML {
	out := make([]render.HTML, 0, len(items))
	for _, it := range items {
		if node, ok := it.(map[string]any); ok && nodeType(node) == wantType {
			out = append(out, fn(node))
		}
	}
	return out
}

func renderCodeBlock(node map[string]any) render.HTML {
	attrs := map[string]string{}
	lang := strings.TrimSpace(attrString(node, "language"))
	if lang != "" {
		attrs["class"] = "language-" + sanitizeLanguageClass(lang)
	}
	return render.Tag("pre", nil, render.Tag("code", attrs, highlightHTML(codeBlockText(node), lang)...))
}

func highlightHTML(code, lang string) []render.HTML {
	toks := highlightCode(code, lang)
	if len(toks) == 0 {
		return []render.HTML{render.Text(code)}
	}
	out, pos := make([]render.HTML, 0, len(toks)*2+1), 0
	for _, t := range toks {
		if t.From > pos {
			out = append(out, render.Text(code[pos:t.From]))
		}
		out = append(out, render.Tag("span", map[string]string{"class": "hl-" + string(t.Type)}, render.Text(code[t.From:t.To])))
		pos = t.To
	}
	if pos < len(code) {
		out = append(out, render.Text(code[pos:]))
	}
	return out
}

func renderTaskItem(node map[string]any) render.HTML {
	cb := map[string]string{"type": "checkbox", "disabled": "", "aria-checked": "false"}
	if attrBool(node, "checked", false) {
		cb["checked"], cb["aria-checked"] = "", "true"
	}
	return render.Tag("li", map[string]string{"class": "richtext-task-item"},
		render.VoidTag("input", cb),
		render.Tag("div", nil, renderUnwrapped(node)),
	)
}

func renderCallout(node map[string]any) render.HTML {
	variant := normalizeVariant(attrString(node, "variant"))
	body := renderBlocks(contentOf(node))
	if icon := strings.TrimSpace(attrString(node, "icon")); icon != "" {
		body = append([]render.HTML{render.Tag("span", map[string]string{"class": "richtext-callout__icon", "aria-hidden": "true"}, render.Text(icon))}, body...)
	}
	return render.Tag("div", map[string]string{"class": "richtext-callout richtext-callout--" + variant, "data-variant": variant}, body...)
}

func renderToggle(node map[string]any) render.HTML {
	attrs := map[string]string{"class": "richtext-toggle"}
	if attrBool(node, "open", false) {
		attrs["open"] = ""
	}
	var summary render.HTML
	var body []render.HTML
	summarySet := false
	for _, c := range contentOf(node) {
		cn, ok := c.(map[string]any)
		if !ok {
			continue
		}
		if nodeType(cn) == "toggle_summary" {
			summary, summarySet = render.Tag("summary", map[string]string{"class": "richtext-toggle__summary"}, renderInline(contentOf(cn))), true
		} else if h, ok := renderBlock(cn); ok {
			body = append(body, h)
		}
	}
	if !summarySet {
		summary = render.Tag("summary", map[string]string{"class": "richtext-toggle__summary"}, render.Text("Details"))
	}
	return render.Tag("details", attrs, summary, render.Tag("div", map[string]string{"class": "richtext-toggle__body"}, body...))
}

func renderColumns(node map[string]any) render.HTML {
	count := 2
	if attrInt(node, "count", 2) == 3 {
		count = 3
	}
	cols := renderFiltered(contentOf(node), "column", func(cn map[string]any) render.HTML {
		return render.Tag("div", map[string]string{"class": "richtext-column"}, renderBlocks(contentOf(cn))...)
	})
	return render.Tag("div", map[string]string{"class": "richtext-columns", "data-count": strconv.Itoa(count)}, cols...)
}

func renderImage(node map[string]any) (render.HTML, bool) {
	src := sanitizeURL(attrString(node, "src"))
	if src == "" {
		return "", false
	}
	attrs := map[string]string{"src": src, "alt": attrString(node, "alt")}
	if title := attrString(node, "title"); title != "" {
		attrs["title"] = title
	}
	if w := attrInt(node, "width", 0); w > 0 {
		attrs["width"] = strconv.Itoa(w)
	}
	return render.VoidTag("img", attrs), true
}

func renderTable(node map[string]any) render.HTML {
	var thead, tbody []render.HTML
	inHeader := true
	for _, r := range contentOf(node) {
		rn, ok := r.(map[string]any)
		if !ok || nodeType(rn) != "table_row" {
			continue
		}
		row := renderTableRow(rn)
		if inHeader && rowIsAllHeader(rn) {
			thead = append(thead, row)
		} else {
			inHeader = false
			tbody = append(tbody, row)
		}
	}
	var children []render.HTML
	if len(thead) > 0 {
		children = append(children, render.Tag("thead", nil, thead...))
	}
	if len(tbody) > 0 || len(thead) > 0 {
		children = append(children, render.Tag("tbody", nil, tbody...))
	}
	return render.Tag("table", map[string]string{"class": "richtext-table"}, children...)
}

func renderTableRow(node map[string]any) render.HTML {
	var cells []render.HTML
	for _, c := range contentOf(node) {
		cn, ok := c.(map[string]any)
		if !ok {
			continue
		}
		t := nodeType(cn)
		if t != "table_header" && t != "table_cell" {
			continue
		}
		tag := "td"
		if t == "table_header" {
			tag = "th"
		}
		attrs := map[string]string{}
		if cs := attrInt(cn, "colspan", 1); cs > 1 {
			attrs["colspan"] = strconv.Itoa(cs)
		}
		if rs := attrInt(cn, "rowspan", 1); rs > 1 {
			attrs["rowspan"] = strconv.Itoa(rs)
		}
		if cw := colwidthAttr(cn); cw != "" {
			attrs["data-colwidth"] = cw
		}
		cells = append(cells, render.Tag(tag, attrs, renderUnwrapped(cn)))
	}
	return render.Tag("tr", nil, cells...)
}

func renderInline(nodes []any) render.HTML {
	parts := make([]render.HTML, 0, len(nodes))
	for _, n := range nodes {
		node, ok := n.(map[string]any)
		if !ok {
			continue
		}
		if nodeType(node) == "text" {
			parts = append(parts, renderMarks(textOf(node), marksOf(node)))
		} else {
			parts = append(parts, renderInline(contentOf(node)))
		}
	}
	return render.Join(parts...)
}

var markDepthMap = map[string]int{
	"link": 1, "strong": 2, "em": 3, "underline": 4, "strike": 5, "code": 6, "textColor": 7, "bgColor": 8,
}

func markDepth(t string) int {
	if d, ok := markDepthMap[t]; ok {
		return d
	}
	return 9
}

func renderMarks(text string, marks []any) render.HTML {
	ordered := make([]map[string]any, 0, len(marks))
	for _, m := range marks {
		if mark, ok := m.(map[string]any); ok {
			ordered = append(ordered, mark)
		}
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		return markDepth(nodeType(ordered[i])) > markDepth(nodeType(ordered[j]))
	})
	h := render.Text(text)
	for _, mark := range ordered {
		h = wrapMark(mark, h)
	}
	return h
}

var simpleMarkTags = map[string]string{
	"strong": "strong", "em": "em", "code": "code", "strike": "del", "underline": "u",
}

func wrapMark(mark map[string]any, inner render.HTML) render.HTML {
	t := nodeType(mark)
	if tag, ok := simpleMarkTags[t]; ok {
		return render.Tag(tag, nil, inner)
	}
	switch t {
	case "link":
		href := sanitizeURL(attrString(mark, "href"))
		if href == "" {
			return inner
		}
		attrs := map[string]string{"href": href, "rel": "noopener noreferrer"}
		lower := strings.ToLower(href)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
			attrs["target"] = "_blank"
		}
		if title := attrString(mark, "title"); title != "" {
			attrs["title"] = title
		}
		return render.Tag("a", attrs, inner)
	case "textColor":
		if slot := normalizeColorSlot(attrString(mark, "color")); slot != "" {
			return render.Tag("span", map[string]string{"style": "color:var(--richtext-fg-" + slot + ",var(" + fgFallback[slot] + "))"}, inner)
		}
	case "bgColor":
		if slot := normalizeColorSlot(attrString(mark, "color")); slot != "" {
			return render.Tag("span", map[string]string{"style": "background-color:var(--richtext-bg-" + slot + ",var(" + bgFallback[slot] + "));color:var(--richtext-bg-ink,#1b1f24)"}, inner)
		}
	}
	return inner
}

func sanitizeURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	lower := strings.ToLower(s)
	if strings.HasPrefix(lower, "http:") || strings.HasPrefix(lower, "https:") || strings.HasPrefix(lower, "mailto:") {
		return s
	}
	if ci := strings.IndexByte(s, ':'); ci >= 0 {
		if si := strings.IndexByte(s, '/'); si < 0 || ci < si {
			return ""
		}
	}
	return s
}

func sanitizeLanguageClass(lang string) string {
	var b strings.Builder
	for _, r := range lang {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '+' || r == '-' || r == '.' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func normalizeColorSlot(name string) string {
	slot := strings.ToLower(strings.TrimSpace(name))
	if _, ok := colorSlots[slot]; ok {
		return slot
	}
	return ""
}

func normalizeVariant(v string) string {
	switch s := strings.ToLower(strings.TrimSpace(v)); s {
	case "info", "warn", "success", "danger", "note":
		return s
	}
	return "info"
}

func nodeType(n map[string]any) string        { s, _ := n["type"].(string); return s }
func contentOf(n map[string]any) []any        { c, _ := n["content"].([]any); return c }
func textOf(n map[string]any) string          { s, _ := n["text"].(string); return s }
func marksOf(n map[string]any) []any          { m, _ := n["marks"].([]any); return m }
func attrsOf(n map[string]any) map[string]any { a, _ := n["attrs"].(map[string]any); return a }

func alignAttrs(n map[string]any) map[string]string {
	switch a := attrString(n, "align"); a {
	case "center", "right", "justify":
		return map[string]string{"style": "text-align:" + a}
	}
	return nil
}

func attrString(n map[string]any, key string) string {
	v := attrsOf(n)[key]
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func attrBool(n map[string]any, key string, def bool) bool {
	if b, ok := attrsOf(n)[key].(bool); ok {
		return b
	}
	return def
}

func attrInt(n map[string]any, key string, def int) int {
	switch x := attrsOf(n)[key].(type) {
	case float64:
		return int(x)
	case int:
		return x
	case int64:
		return int(x)
	}
	return def
}

func codeBlockText(node map[string]any) string {
	var b strings.Builder
	for _, c := range contentOf(node) {
		if cn, ok := c.(map[string]any); ok && nodeType(cn) == "text" {
			b.WriteString(textOf(cn))
		}
	}
	return b.String()
}

func renderUnwrapped(node map[string]any) render.HTML {
	kids := contentOf(node)
	if len(kids) == 1 {
		if pn, ok := kids[0].(map[string]any); ok && nodeType(pn) == "paragraph" {
			return renderInline(contentOf(pn))
		}
	}
	return render.Join(renderBlocks(kids)...)
}

func colwidthAttr(node map[string]any) string {
	cw, _ := attrsOf(node)["colwidth"].([]any)
	if len(cw) == 0 {
		return ""
	}
	parts := make([]string, 0, len(cw))
	for _, w := range cw {
		switch x := w.(type) {
		case float64:
			parts = append(parts, strconv.Itoa(int(x)))
		case int:
			parts = append(parts, strconv.Itoa(x))
		default:
			return ""
		}
	}
	return strings.Join(parts, ",")
}

func rowIsAllHeader(node map[string]any) bool {
	cells := contentOf(node)
	if len(cells) == 0 {
		return false
	}
	for _, c := range cells {
		if cn, ok := c.(map[string]any); !ok || nodeType(cn) != "table_header" {
			return false
		}
	}
	return true
}
