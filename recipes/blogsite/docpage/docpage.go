// Package docpage renders a three-column documentation/article page with collapsible rails.
package docpage

import (
	"context"

	"github.com/DonaldMurillo/gofastr/core-ui/html"
	"github.com/DonaldMurillo/gofastr/core/i18n"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework/i18nui"
)

type Config struct {
	Nav, Crumbs, Body, Pager, Toc render.HTML
}

func Render(cfg Config) render.HTML {
	return Style.Scope(html.Div(html.DivConfig{},
		html.Div(html.DivConfig{Class: Style.Nav()}, cfg.Nav),
		html.Article(html.ArticleConfig{Class: Style.Article()},
			html.Div(html.DivConfig{Class: Style.Crumbs()}, cfg.Crumbs),
			cfg.Body, cfg.Pager),
		html.Div(html.DivConfig{Class: Style.Toc()}, cfg.Toc),
	))
}

type PagerConfig struct {
	Ctx                                      context.Context
	PrevHref, PrevLabel, NextHref, NextLabel string
	PrevDir, NextDir                         string
}

func Pager(cfg PagerConfig) render.HTML {
	if cfg.PrevHref == "" && cfg.NextHref == "" {
		return ""
	}
	ctx := cfg.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if cfg.PrevDir == "" {
		cfg.PrevDir = i18nui.PaginationPrevious.Text(ctx)
	}
	if cfg.NextDir == "" {
		cfg.NextDir = i18nui.PaginationNext.Text(ctx)
	}
	card := func(href, dir, label string, next bool) render.HTML {
		return html.LinkHTML(html.LinkHTMLConfig{
			Href: href, Class: Style.PageWith(PageVariants{Next: next}),
			Content: render.Join(
				html.Span(html.TextConfig{Class: Style.Dir()}, render.Text(dir)),
				html.Span(html.TextConfig{Class: Style.PageTitle()}, render.Text(label)),
			),
		})
	}
	var prev, next render.HTML
	if cfg.PrevHref != "" {
		prev = card(cfg.PrevHref, cfg.PrevDir, cfg.PrevLabel, false)
	}
	if cfg.NextHref != "" {
		next = card(cfg.NextHref, cfg.NextDir, cfg.NextLabel, true)
	}
	return html.Nav(html.NavConfig{Class: Style.Pager(), Label: MorePosts.Text(ctx)}, prev, next)
}

var MorePosts = i18n.Define("blogsite.nav.morePosts", "More posts")
