//go:build chromium

package docpage_test

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http/httptest"
	"testing"

	"github.com/DonaldMurillo/gofastr-plugins/recipes/blogsite/docpage"
	"github.com/DonaldMurillo/gofastr/core-ui/app"
	"github.com/DonaldMurillo/gofastr/core-ui/html"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/testkit/axetest"
	"github.com/DonaldMurillo/gofastr/framework/ui"
	"github.com/DonaldMurillo/gofastr/framework/ui/theme"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

type geometry struct {
	ViewW, ScrollW, ScopePadLeft, ProseMeasure           float64
	Scope, Nav, Article, Toc, Pager, PageNext, Container []float64
	NavDisplay, TocDisplay                               string
}

func TestDocPageLayoutPromises(t *testing.T) {
	article := func(paras int) render.HTML {
		out := []render.HTML{
			html.Heading(html.HeadingConfig{Level: 1}, render.Text("Getting started")),
			html.Paragraph(html.TextConfig{}, render.Text("The first paragraph of the article.")),
		}
		for i := range paras {
			out = append(out,
				html.Heading(html.HeadingConfig{Level: 2}, render.Text(fmt.Sprintf("Section %d", i+1))),
				html.Paragraph(html.TextConfig{}, render.Text(fmt.Sprintf("Paragraph %d of a long article that wraps onto several lines at every width the page is read at.", i))),
			)
		}
		return render.Join(out...)
	}
	navRail := html.Nav(html.NavConfig{Label: "Browse the help"}, html.UnorderedList(html.ListConfig{},
		html.ListItem(html.ListItemConfig{}, html.Link(html.LinkConfig{Href: "/help/start", Text: "Getting started"})),
		html.ListItem(html.ListItemConfig{}, html.Link(html.LinkConfig{Href: "/help/billing", Text: "Billing"})),
	))
	tocRail := html.Nav(html.NavConfig{Label: "On this page"}, html.UnorderedList(html.ListConfig{},
		html.ListItem(html.ListItemConfig{}, html.Link(html.LinkConfig{Href: "#s1", Text: "Section 1"})),
		html.ListItem(html.ListItemConfig{}, html.Link(html.LinkConfig{Href: "#s2", Text: "Section 2"})),
	))
	crumbs := html.Nav(html.NavConfig{Label: "Breadcrumb"}, html.Link(html.LinkConfig{Href: "/help", Text: "Help"}))
	shell := func(cfg docpage.Config) render.HTML {
		return ui.Stack(ui.StackConfig{Screen: true, Gap: ui.GapNone},
			html.Main(html.MainConfig{}, ui.Container(ui.ContainerConfig{Width: ui.ContainerPage, Pad: ui.ContainerPadPage}, docpage.Render(cfg))))
	}
	emptyDiv := html.Div(html.DivConfig{}, render.HTML(""))

	site := app.NewApp("Docs")
	site.WithTheme(theme.Default().Extend(docpage.Tokens))
	for route, cfg := range map[string]docpage.Config{
		"/":               {Nav: navRail, Crumbs: crumbs, Body: article(4), Pager: docpage.Pager(docpage.PagerConfig{PrevHref: "/help/a", PrevLabel: "Setup", NextHref: "/help/c", NextLabel: "Billing"}), Toc: tocRail},
		"/short":          {Nav: navRail, Body: article(0), Toc: emptyDiv},
		"/plain":          {Body: article(2)},
		"/no-nav":         {Body: article(2), Toc: tocRail},
		"/no-toc":         {Nav: navRail, Body: article(2)},
		"/nav-plus-empty": {Nav: render.Join(navRail, emptyDiv), Body: article(2), Toc: tocRail},
		"/railless":       {Body: article(2), Pager: docpage.Pager(docpage.PagerConfig{PrevHref: "/posts/a", PrevLabel: "A post", NextHref: "/posts/c", NextLabel: "C post"})},
	} {
		site.RegisterScreen(app.NewScreen(route, app.NewStaticComponent(shell(cfg))), nil)
	}
	host := uihost.New(site)
	fw := framework.NewApp()
	fw.Use(host.RouteMatchMiddleware())
	fw.Mount(host)
	if err := fw.InitPlugins(); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(fw.Router())
	defer srv.Close()
	browser := axetest.NewBrowser(t)

	const measure = `(()=>{const r=s=>{const e=document.querySelector(s);if(!e)return null;const b=e.getBoundingClientRect();return [b.x,b.y,b.width,b.height]};
const d='[data-cui-scope="docpage"]',root=document.querySelector(d),nav=document.querySelector(d+' .nav'),toc=document.querySelector(d+' .toc');
const probe=document.createElement('div');probe.style.cssText='position:absolute;inline-size:var(--size-prose-measure)';document.body.appendChild(probe);
const prose=probe.getBoundingClientRect().width;probe.remove();
return JSON.stringify({ViewW:innerWidth,ScrollW:document.documentElement.scrollWidth,
Scope:r(d),ScopePadLeft:root?parseFloat(getComputedStyle(root).paddingLeft):null,
Nav:r(d+' .nav'),NavDisplay:nav?getComputedStyle(nav).display:null,
Article:r(d+' .article'),Toc:r(d+' .toc'),TocDisplay:toc?getComputedStyle(toc).display:null,
Pager:r(d+' .pager'),PageNext:r(d+' .page.next'),ProseMeasure:prose,Container:r('[data-cui-comp="ui-container"]')})})()`
	at := func(width int64, path string) (g geometry) {
		t.Helper()
		ctx, cancel := axetest.NewTab(t, browser)
		defer cancel()
		var raw string
		if err := chromedp.Run(ctx, page.BringToFront(), chromedp.EmulateViewport(width, 800),
			chromedp.Navigate(srv.URL+path), chromedp.Poll(`!!window.__gofastr`, nil), chromedp.Evaluate(measure, &raw)); err != nil {
			t.Fatalf("chromedp at %d %s: %v", width, path, err)
		}
		if err := json.Unmarshal([]byte(raw), &g); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		return g
	}
	shown := func(b []float64) bool { return b != nil && b[2] > 0 && b[3] > 0 }
	near := func(a, b float64) bool { return math.Abs(a-b) <= 1 }

	t.Run("three-columns-at-lg", func(t *testing.T) {
		g := at(1280, "/")
		if !shown(g.Nav) || !shown(g.Article) || !shown(g.Toc) || !(g.Nav[0] < g.Article[0] && g.Article[0] < g.Toc[0]) ||
			!near(g.Nav[1], g.Toc[1]) || g.Nav[2] < 100 || g.Toc[2] < 100 || !shown(g.Pager) || !shown(g.PageNext) {
			t.Errorf("three-column layout mismatch: %+v", g)
		}
	})
	t.Run("empty-toc-collapses", func(t *testing.T) {
		fullPage, shortPage := at(1280, "/"), at(1280, "/short")
		if shortPage.TocDisplay != "none" || shortPage.Article[2]-fullPage.Article[2] < 150 {
			t.Errorf("empty toc did not collapse: toc=%q short=%v full=%v", shortPage.TocDisplay, shortPage.Article, fullPage.Article)
		}
	})
	t.Run("no-rails-centred-column", func(t *testing.T) {
		g := at(1280, "/plain")
		left, right := g.Article[0], g.ViewW-(g.Article[0]+g.Article[2])
		if g.NavDisplay != "none" || g.TocDisplay != "none" || !shown(g.Article) || math.Abs(left-right) > 2 || g.Article[2] > g.ProseMeasure+1 {
			t.Errorf("plain centred mismatch: %+v", g)
		}
	})
	t.Run("no-rails-one-column-on-phone", func(t *testing.T) {
		if g := at(375, "/plain"); g.ScrollW > g.ViewW+1 || !shown(g.Article) || g.NavDisplay != "none" {
			t.Errorf("plain phone mismatch: %+v", g)
		}
	})
	t.Run("unset-nav-drops-left-rail", func(t *testing.T) {
		if g := at(1280, "/no-nav"); g.NavDisplay != "none" || !shown(g.Article) || !shown(g.Toc) || !(g.Article[0] < g.Toc[0]) || !near(g.Article[0], g.Scope[0]+g.ScopePadLeft) {
			t.Errorf("no-nav mismatch: %+v", g)
		}
	})
	t.Run("populated-nav-beside-empty-child-stays", func(t *testing.T) {
		if g := at(1280, "/nav-plus-empty"); g.NavDisplay == "none" || !shown(g.Nav) || !shown(g.Article) || !(g.Nav[0] < g.Article[0]) {
			t.Errorf("nav-plus-empty 1280 mismatch: %+v", g)
		}
	})
	t.Run("nav-plus-empty-stays-at-1000", func(t *testing.T) {
		if g := at(1000, "/nav-plus-empty"); g.NavDisplay == "none" || !shown(g.Nav) || !shown(g.Article) || !(g.Nav[0]+g.Nav[2] <= g.Article[0]) {
			t.Errorf("nav-plus-empty 1000 mismatch: %+v", g)
		}
	})
	t.Run("unset-toc-collapses-too", func(t *testing.T) {
		fullPage, g := at(1280, "/"), at(1280, "/no-toc")
		if g.TocDisplay != "none" || !shown(g.Nav) || !shown(g.Article) || !(g.Nav[0] < g.Article[0]) || g.Article[2]-fullPage.Article[2] < 150 {
			t.Errorf("no-toc mismatch: %+v", g)
		}
	})
	t.Run("below-lg-drops-toc", func(t *testing.T) {
		if g := at(900, "/"); g.TocDisplay != "none" || !shown(g.Nav) || !shown(g.Article) || !(g.Nav[0] < g.Article[0]) {
			t.Errorf("900px mismatch: %+v", g)
		}
	})
	t.Run("one-column-on-phone", func(t *testing.T) {
		if g := at(375, "/"); g.ScrollW > g.ViewW+1 || !shown(g.Nav) || !shown(g.Article) || !near(g.Nav[0], g.Article[0]) || g.Article[1] < g.Nav[1]+g.Nav[3] || !shown(g.Pager) || !near(g.PageNext[0], g.Pager[0]) {
			t.Errorf("phone mismatch: %+v", g)
		}
	})
	t.Run("railless-centres-the-article", func(t *testing.T) {
		g := at(1280, "/railless")
		if shown(g.Nav) || shown(g.Toc) || !shown(g.Article) || !near(g.Article[0]+g.Article[2]/2, g.Container[0]+g.Container[2]/2) ||
			g.Article[2] > g.Container[2]-200 || !shown(g.Pager) || !shown(g.PageNext) {
			t.Errorf("railless 1280 mismatch: %+v", g)
		}
		if p := at(375, "/railless"); p.ScrollW > p.ViewW+1 || !shown(p.Article) || !near(p.Article[0]+p.Article[2]/2, p.Container[0]+p.Container[2]/2) {
			t.Errorf("railless 375 mismatch: %+v", p)
		}
	})
}
