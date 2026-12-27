package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/DonaldMurillo/gofastr-plugins/recipes/blogsite/sitefooter"
	"github.com/DonaldMurillo/gofastr-plugins/recipes/blogsite/siteheader"
	appui "github.com/DonaldMurillo/gofastr/core-ui/app"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework/ui"
)

const (
	siteName = "Notes on a flat file"
	tagline  = "A blog that is a directory of markdown files."
)

func newLayout(site *Site) *appui.Layout {
	return appui.NewLayout("site", appui.LayoutSpec{}, func(ctx context.Context, l *appui.LayoutTree) render.HTML {
		return ui.Stack(ui.StackConfig{Screen: true, StickyHeader: true, Gap: ui.GapNone},
			siteheader.Render(siteheader.Config{Ctx: ctx, Name: siteName, Links: navLinks(site), Actions: ui.ThemeToggle(ui.ThemeToggleConfig{})}),
			ui.Container(ui.ContainerConfig{Width: ui.ContainerPage, Pad: ui.ContainerPadPage}, l.Primary()),
			siteFooter(site),
		)
	})
}

func navLinks(site *Site) []siteheader.Link {
	nav := []siteheader.Link{
		{Label: "Posts", Href: "/"},
		{Label: "Tags", Href: "/tags", Section: true},
		{Label: "Archive", Href: "/archive"},
		{Label: "Search", Href: "/search"},
	}
	for _, p := range site.Pages {
		if p.Menu != "" {
			nav = append(nav, siteheader.Link{Label: p.Menu, Href: "/" + p.Slug})
		}
	}
	return nav
}

func siteFooter(site *Site) render.HTML {
	tagLinks := make([]sitefooter.Link, 0, 5)
	for _, t := range site.Tags[:min(len(site.Tags), 5)] {
		tagLinks = append(tagLinks, sitefooter.Link{Label: fmt.Sprintf("%s (%d)", t.Tag, t.Count), Href: "/tags/" + t.Slug})
	}
	return sitefooter.Render(sitefooter.Config{
		Name: siteName, Tagline: tagline,
		Columns: []sitefooter.Column{
			{Title: "Read", Links: []sitefooter.Link{{Label: "All posts", Href: "/"}, {Label: "Archive", Href: "/archive"}, {Label: "Tags", Href: "/tags"}}},
			{Title: "Tags", Links: tagLinks},
			{Title: "Subscribe", Links: []sitefooter.Link{{Label: "RSS", Href: "/feed.xml"}, {Label: "JSON Feed", Href: "/feed.json"}, {Label: "Sitemap", Href: "/sitemap.xml"}}},
			{Title: "Project", Links: []sitefooter.Link{{Label: "Source on GitHub", Href: recipeSourceURL}}},
		},
		Note: fmt.Sprintf("%d posts, %d tags.", len(site.Posts), len(site.Tags)),
	})
}

func postCard(p *Post) render.HTML {
	return ui.Card(ui.CardConfig{Heading: p.Title, Description: p.Summary, Href: "/posts/" + p.Slug, Footer: ui.Muted(render.Text(postMeta(p)))})
}

func postMeta(p *Post) string {
	parts := []string{p.Date.Format("2 January 2006"), strconv.Itoa(p.ReadingMinutes()) + " min read"}
	if p.Author != "" {
		parts = append(parts, p.Author)
	}
	return strings.Join(parts, " · ")
}

func tagChips(tags []string) render.HTML {
	if len(tags) == 0 {
		return ""
	}
	chips := make([]render.HTML, 0, len(tags))
	for _, t := range tags {
		chips = append(chips, ui.Tag(ui.TagConfig{Label: t, Href: "/tags/" + TagSlug(t)}))
	}
	return ui.Cluster(ui.ClusterConfig{Gap: ui.GapXS}, chips...)
}

func postList(posts []*Post, emptyTitle, emptyDescription string) render.HTML {
	if len(posts) == 0 {
		return ui.EmptyState(ui.EmptyStateConfig{
			Title: emptyTitle, Description: emptyDescription, HeadingLevel: 2,
			Action: ui.LinkButton(ui.LinkButtonConfig{Label: "All posts", Href: "/", Variant: ui.ButtonSecondary}),
		})
	}
	cards := make([]render.HTML, 0, len(posts))
	for _, p := range posts {
		cards = append(cards, postCard(p))
	}
	return ui.Grid(ui.GridConfig{Min: "20rem", Gap: ui.GapLG}, cards...)
}
