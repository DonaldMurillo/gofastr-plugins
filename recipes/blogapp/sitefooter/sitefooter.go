// Package sitefooter renders the app's contentinfo landmark colophon.
package sitefooter

import (
	"github.com/DonaldMurillo/gofastr/core-ui/html"
	"github.com/DonaldMurillo/gofastr/core/render"
)

type Link struct{ Label, Href string }
type Column struct {
	Title string
	Links []Link
}
type Config struct {
	Name, Tagline string
	Columns       []Column
	Language      render.HTML
	Note          string
}

func Render(cfg Config) render.HTML {
	lead := []render.HTML{html.Link(html.LinkConfig{Href: "/", Text: cfg.Name, Class: Style.Brand()})}
	if cfg.Tagline != "" {
		lead = append(lead, html.Paragraph(html.TextConfig{Class: Style.Tagline()}, render.Text(cfg.Tagline)))
	}
	if cfg.Language != "" {
		lead = append(lead, html.Div(html.DivConfig{Class: Style.Language()}, cfg.Language))
	}
	cols := make([]render.HTML, 0, len(cfg.Columns))
	for _, c := range cfg.Columns {
		items := make([]render.HTML, 0, len(c.Links))
		for _, l := range c.Links {
			items = append(items, html.ListItem(html.ListItemConfig{}, html.Link(html.LinkConfig{Href: l.Href, Text: l.Label})))
		}
		cols = append(cols, html.Div(html.DivConfig{},
			html.Heading(html.HeadingConfig{Level: 2, Class: Style.Title()}, render.Text(c.Title)),
			html.UnorderedList(html.ListConfig{Class: Style.Links()}, items...)))
	}
	var note render.HTML
	if cfg.Note != "" {
		note = html.Paragraph(html.TextConfig{Class: Style.Note()}, render.Text(cfg.Note))
	}
	return Style.Scope(html.Footer(html.FooterConfig{ContentInfo: true},
		html.Div(html.DivConfig{Class: Style.Inner()},
			html.Div(html.DivConfig{Class: Style.Top()},
				html.Div(html.DivConfig{}, lead...),
				html.Div(html.DivConfig{Class: Style.Columns()}, cols...)),
			note)))
}
