package richtext

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/DonaldMurillo/gofastr/core/content"
	"github.com/DonaldMurillo/gofastr/core/content/prosemirror"
	"github.com/DonaldMurillo/gofastr/core/i18n"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework/contentui"
	"github.com/DonaldMurillo/gofastr/framework/headless"
	"github.com/DonaldMurillo/gofastr/framework/pluginhost"
	"github.com/DonaldMurillo/gofastr/framework/ui"
)

// own is what the editor's name for an app's own block or mark starts with
// (OWN in js/src/content.ts).
const own = "app:"

var (
	cannotOpen = i18n.Define("richtext.cannot_open", "This editor cannot open this article, so it is shown and not editable here. Saving the form leaves it as it is.")
	notSent    = i18n.Define("richtext.not_sent", "The editor did not answer, so nothing was saved. Copy your latest changes before you reload the page.")
)

// Field is a content field edited with this editor: a schema.JSON field that
// stores the blocks and marks set allows, nil for the standard ones, in
// GoFastr's content format. Its slash menu lists the app's own blocks, and a
// form made from their Fields sets their properties.
//
//	field := editor.Field(set)
//	field.Attach(app, "posts", "body")
//	kinds["article"] = field.Kind()
//
// The page needs the plugin registered on the app and [UIHostOption] on its
// UIHost. Images can be uploaded when the plugin has a [WithUploadHandler].
func (p *Plugin) Field(set *contentui.Set) contentui.Field {
	if set == nil {
		set = contentui.New(contentui.Config{})
	}
	return contentui.Field{Set: set, Editor: contentui.Editor{Format: ContentFormat(set), Input: p.articleInput}}
}

func (p *Plugin) articleInput(c contentui.EditorContext) render.HTML {
	caps := slices.DeleteFunc(p.Capabilities(), func(name string) bool {
		return name == "upload:images" && !p.uploads
	})
	init := struct {
		Type    string            `json:"type"`
		Doc     json.RawMessage   `json:"doc"`
		Catalog contentui.Catalog `json:"catalog"`
		Label   string            `json:"label"`
	}{"richtext-content", nil, c.Set.Catalog(), c.Label}
	page := render.HTML("")
	if c.Document != "" {
		init.Doc = json.RawMessage(c.Document)
		if d, err := ContentFormat(c.Set).Decode([]byte(c.Document)); err == nil {
			page = c.Set.Render(c.Ctx, d, contentui.Options{})
		}
	}
	doc, err := json.Marshal(init)
	if err != nil {
		panic("richtext: " + err.Error()) // Document is JSON: ContentFormat wrote it
	}
	note := func(part string, status ui.StatusVariant, text i18n.Phrase) render.HTML {
		callout := ui.Callout(ui.CalloutConfig{Variant: status, Title: c.Label}, render.Text(text.Text(c.Ctx)))
		return render.Tag("div", map[string]string{"data-richtext-note": part, "hidden": ""}, callout)
	}
	return ui.FormField(ui.FormFieldConfig{
		Label: c.Label, For: c.Control.ID, Help: c.Help, Required: c.Control.Required,
		Input: func(control headless.FieldControl) render.HTML {
			return render.Join(
				note("cannot-open", ui.StatusWarning, cannotOpen),
				note("not-sent", ui.StatusDanger, notSent),
				pluginhost.MountMarker(pluginhost.MountConfig{
					Plugin: Name, DocID: c.Name, MinHeight: defaultMinHeight, Doc: string(doc), Fallback: page,
					Capabilities: strings.Join(caps, ","),
					Attributes: []pluginhost.Attribute{
						{Name: "id", Value: control.ID},
						{Name: "data-fui-plugin-for", Value: c.Name},
						{Name: "data-richtext-label", Value: c.Label},
						{Name: "data-richtext-describedby", Value: control.DescribedBy},
					},
					Fields: []pluginhost.Field{{Name: c.Name, Value: c.Document}},
				}),
			)
		},
	})
}

// ContentFormat converts between what the editor holds and GoFastr's content
// format, for the blocks and marks set allows. It refuses to open a document
// with anything else in it, which the editor would drop.
func ContentFormat(set *contentui.Set) content.Format {
	catalog := set.Catalog()
	allowed := map[string]bool{}
	for _, b := range catalog.Blocks {
		allowed[b.Name] = true
	}
	s := prosemirror.Schema{
		Name:  Name,
		Nodes: map[string]string{content.Paragraph: "paragraph", "break": "hard_break"},
		Marks: map[string]string{},
		Attrs: map[string]string{
			"paragraph.align": "align", "heading.align": "align", "heading.level": "level", "code.language": "language", "code.meta": "meta",
			"list.start": "start", "list_item.checked": "checked", "callout.variant": "variant", "callout.title": "title",
			"table_cell.colspan": "colspan", "table_cell.rowspan": "rowspan", "table_cell.align": "align",
			"link.href": "href", "link.title": "title",
		},
		Custom: map[string]prosemirror.Custom{},
	}
	// A block with parts is there only with all of them, as in contentSchema.
	for _, group := range []struct {
		blocks []string
		nodes  map[string]string
	}{
		{[]string{content.Heading}, map[string]string{content.Heading: "heading"}},
		{[]string{content.Quote}, map[string]string{content.Quote: "blockquote"}},
		{[]string{content.Code}, map[string]string{content.Code: "code_block"}},
		{[]string{content.Divider}, map[string]string{content.Divider: "divider"}},
		{[]string{content.Callout}, map[string]string{content.Callout: "callout"}},
		{[]string{content.Columns, content.Column}, map[string]string{content.Columns: "columns", content.Column: "column"}},
		{[]string{content.List, content.ListItem}, map[string]string{
			"list.bullet": "bullet_list", "list.number": "ordered_list", content.ListItem: "list_item",
			"list.check": "task_list", "list_item.check": "task_item",
		}},
		{[]string{content.Table, content.TableRow, content.TableCell}, map[string]string{
			content.Table: "table", content.TableRow: "table_row", content.TableCell: "table_cell", "table_cell.header": "table_header",
		}},
	} {
		if slices.ContainsFunc(group.blocks, func(name string) bool { return !allowed[name] }) {
			continue
		}
		for block, node := range group.nodes {
			s.Nodes[block] = node
		}
	}
	if allowed[content.Toggle] {
		s.Custom["toggle"] = prosemirror.Custom{Block: content.Toggle, Decode: decodeToggle, Encode: encodeToggle}
	}
	for _, b := range catalog.Blocks {
		switch {
		case b.Own:
			s.Custom[own+b.Name] = custom(b)
		case b.Name == content.Image:
			s.Custom["image"] = custom(b)
		}
	}
	names := map[string]string{
		content.Bold: "strong", content.Italic: "em", content.Underline: "underline", content.Strike: "strike", content.InlineCode: "code",
		content.Link: "link", content.Highlight: "highlight", content.Subscript: "subscript", content.Superscript: "superscript",
	}
	for _, m := range catalog.Marks {
		if m.Own {
			s.Marks[m.Name] = own + m.Name
		} else {
			s.Marks[m.Name] = names[m.Name]
		}
	}
	return s.Format()
}

func lost(format string, args ...any) error {
	return fmt.Errorf("content: "+Name+": "+format+": %w", append(args, content.ErrUnsupported)...)
}

type (
	toBlocks = func([]prosemirror.Node) ([]content.Block, error)
	toNodes  = func([]content.Block) ([]prosemirror.Node, error)
)

// custom converts a block whose properties are its node's attributes: an
// image, whose text is its caption, or one of the app's own. The node holds
// the text, the blocks, or an own_text node before the blocks.
func custom(info contentui.BlockInfo) prosemirror.Custom {
	known, _ := info.Fields["properties"].(map[string]any)
	return prosemirror.Custom{
		Block: info.Name,
		Decode: func(n prosemirror.Node, blocks toBlocks) (content.Block, error) {
			b := content.Block{Type: info.Name, Props: map[string]any{}}
			for name, v := range n.Attrs {
				if v != nil {
					b.Props[name] = v
				}
			}
			text, inner := n.Content, []prosemirror.Node(nil)
			switch {
			case !info.Text:
				text, inner = nil, n.Content
			case info.Blocks:
				if len(n.Content) == 0 || n.Content[0].Type != "own_text" {
					return b, lost("a %q does not start with its text", info.Name)
				}
				text, inner = n.Content[0].Content, n.Content[1:]
			}
			if len(text) > 0 {
				line, err := blocks([]prosemirror.Node{{Type: "paragraph", Content: text}})
				if err != nil {
					return b, err
				}
				b.Text = line[0].Text
			}
			var err error
			b.Blocks, err = blocks(inner)
			return b, err
		},
		Encode: func(b content.Block, nodes toNodes) (prosemirror.Node, error) {
			n := prosemirror.Node{Attrs: b.Props}
			for name := range b.Props {
				if known[name] == nil {
					return n, lost("place for the property %q of %q", name, info.Name)
				}
			}
			if len(b.Text) > 0 && !info.Text || len(b.Blocks) > 0 && !info.Blocks {
				return n, lost("place for what is inside a %q", info.Name)
			}
			var text []prosemirror.Node
			if len(b.Text) > 0 {
				line, err := nodes([]content.Block{{Type: content.Paragraph, Text: b.Text}})
				if err != nil {
					return n, err
				}
				text = line[0].Content
			}
			if !info.Blocks {
				n.Content = text
				return n, nil
			}
			inner, err := nodes(orBlank(b.Blocks))
			if info.Text {
				inner = append([]prosemirror.Node{{Type: "own_text", Content: text}}, inner...)
			}
			n.Content = inner
			return n, err
		},
	}
}

// orBlank is blocks, or the empty paragraph the editor needs to put a cursor
// in. Normalize takes it out again.
func orBlank(blocks []content.Block) []content.Block {
	if len(blocks) == 0 {
		return []content.Block{{Type: content.Paragraph}}
	}
	return blocks
}

func decodeToggle(n prosemirror.Node, blocks toBlocks) (content.Block, error) {
	b := content.Block{Type: content.Toggle, Props: map[string]any{"open": n.Attrs["open"] == true}}
	if len(n.Content) != 2 || n.Content[0].Type != "toggle_summary" || n.Content[1].Type != "content" {
		return b, lost("a toggle is not a summary and its content")
	}
	var summary strings.Builder
	for _, t := range n.Content[0].Content {
		if t.Type != "text" || len(t.Marks) > 0 {
			return b, lost("a toggle's summary is plain text")
		}
		summary.WriteString(t.Text)
	}
	b.Props["summary"] = summary.String()
	var err error
	b.Blocks, err = blocks(n.Content[1].Content)
	return b, err
}

func encodeToggle(b content.Block, nodes toNodes) (prosemirror.Node, error) {
	inner, err := nodes(orBlank(b.Blocks))
	summary := prosemirror.Node{Type: "toggle_summary"}
	if s, _ := b.Props["summary"].(string); s != "" {
		summary.Content = []prosemirror.Node{{Type: "text", Text: s}}
	}
	return prosemirror.Node{
		Attrs:   map[string]any{"open": b.Props["open"] == true},
		Content: []prosemirror.Node{summary, {Type: "content", Content: inner}},
	}, err
}
