//go:build chromium

package siteheader_test

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/DonaldMurillo/gofastr-plugins/recipes/relayboard/siteheader"
	"github.com/DonaldMurillo/gofastr/core-ui/app"
	"github.com/DonaldMurillo/gofastr/core-ui/html"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/testkit/axetest"
	"github.com/DonaldMurillo/gofastr/framework/ui"
	"github.com/DonaldMurillo/gofastr/framework/ui/theme"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

type geometry struct {
	ViewW, ViewH, ScrollW                                       float64
	Header, Nav, Toggle, Panel, PanelCTA, BarCTA, Brand, Column []float64
}

func TestHeaderLayoutPromises(t *testing.T) {
	paras := make([]render.HTML, 60)
	for i := range paras {
		paras[i] = html.Paragraph(html.TextConfig{}, render.Text(fmt.Sprintf("Paragraph %d of a long page.", i)))
	}
	pg := ui.Stack(ui.StackConfig{Screen: true, StickyHeader: true, Gap: ui.GapNone},
		siteheader.Render(siteheader.Config{
			Name: "Example", Mark: render.Raw(testMark),
			Links: []siteheader.Link{
				{Label: "Overview", Href: "/"}, {Label: "Pricing", Href: "/pricing"}, {Label: "Help", Href: "/help", Section: true},
			},
			CTA:     siteheader.Link{Label: "Get started", Href: "/pricing"},
			Actions: ui.ThemeToggle(ui.ThemeToggleConfig{Variant: ui.ThemeToggleIcon}),
		}),
		html.Main(html.MainConfig{}, ui.Container(ui.ContainerConfig{Width: ui.ContainerPage}, render.Join(paras...))),
	)
	site := app.NewApp("Header")
	site.WithTheme(theme.Default().Extend(siteheader.Tokens))
	site.RegisterScreen(app.NewScreen("/", app.NewStaticComponent(pg)), nil)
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
const h='[data-cui-scope="siteheader"]';
return JSON.stringify({ViewW:innerWidth,ViewH:innerHeight,ScrollW:document.documentElement.scrollWidth,
Header:r(h),Nav:r(h+' nav[aria-label="Primary"]'),Toggle:r(h+' summary'),
Panel:r(h+' details[open] > summary + *'),PanelCTA:r(h+' details[open] nav + div a'),
BarCTA:r(h+' .bar-cta a'),Brand:r(h+' .brand'),Column:r('main p')})})()`
	runTab := func(width int64, expr string, dst any, act ...chromedp.Action) {
		t.Helper()
		ctx, cancel := axetest.NewTab(t, browser)
		defer cancel()
		var raw string
		actions := append([]chromedp.Action{
			page.BringToFront(), chromedp.EmulateViewport(width, 800),
			chromedp.Navigate(srv.URL + "/"), chromedp.Poll(`!!window.__gofastr`, nil),
		}, append(act, chromedp.Evaluate(expr, &raw))...)
		if err := chromedp.Run(ctx, actions...); err != nil {
			t.Fatalf("chromedp at %d: %v", width, err)
		}
		if err := json.Unmarshal([]byte(raw), dst); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
	}
	at := func(width int64, act ...chromedp.Action) (g geometry) {
		runTab(width, measure, &g, act...)
		return g
	}
	shown := func(b []float64) bool { return b != nil && b[2] > 0 && b[3] > 0 }
	near := func(a, b float64) bool { return math.Abs(a-b) <= 1 }
	toggle := chromedp.Click(`[data-cui-scope="siteheader"] summary`, chromedp.NodeVisible)
	settled := chromedp.Poll(`document.getAnimations().every(a => a.playState === 'finished')`, nil)

	t.Run("wide", func(t *testing.T) {
		g := at(1280)
		if !shown(g.Nav) || !shown(g.BarCTA) || shown(g.Toggle) {
			t.Errorf("wide mismatch: nav=%v cta=%v toggle=%v", g.Nav, g.BarCTA, g.Toggle)
		}
	})
	t.Run("on-the-page-column", func(t *testing.T) {
		if g := at(1440); !near(g.Brand[0], g.Column[0]) || !near(g.BarCTA[0]+g.BarCTA[2], g.Column[0]+g.Column[2]) {
			t.Errorf("bar column mismatch: col=%v brand=%v cta=%v", g.Column, g.Brand, g.BarCTA)
		}
		if g := at(390); !near(g.Brand[0], g.Column[0]) {
			t.Errorf("390 brand edge mismatch: col=%v brand=%v", g.Column[0], g.Brand)
		}
	})
	t.Run("phone", func(t *testing.T) {
		g := at(390)
		if shown(g.Nav) || shown(g.BarCTA) || !shown(g.Toggle) || g.ScrollW > g.ViewW+1 {
			t.Errorf("phone mismatch: nav=%v cta=%v toggle=%v scroll=%v/%v", g.Nav, g.BarCTA, g.Toggle, g.ScrollW, g.ViewW)
		}
	})
	t.Run("phone-menu-open", func(t *testing.T) {
		g := at(390, toggle, chromedp.Poll(`!!document.querySelector('[data-cui-scope="siteheader"] details[open]')`, nil), settled)
		if !shown(g.Panel) || !shown(g.PanelCTA) {
			t.Fatalf("panel=%v panelCTA=%v", g.Panel, g.PanelCTA)
		}
		top := g.Header[1] + g.Header[3]
		if !near(g.Panel[1], top) || !near(g.Panel[0], 0) || !near(g.Panel[2], g.ViewW) || !near(g.Panel[1]+g.Panel[3], g.ViewH) {
			t.Errorf("panel bounds %v != viewport under %v (%vx%v)", g.Panel, top, g.ViewW, g.ViewH)
		}
	})

	type motion struct {
		Longest float64
		Props   []string
		Drawn   bool
	}
	const probe = `(()=>{const p=document.querySelector('[data-cui-scope="siteheader"] details > summary + *');
const as=p.getAnimations({subtree:true});
return JSON.stringify({Longest:Math.max(0,...as.map(a=>{const t=a.effect.getComputedTiming();return t.delay+t.duration})),
Props:as.filter(a=>a.effect.target===p).map(a=>a.transitionProperty),Drawn:p.getBoundingClientRect().height>0})})()`
	runMotion := func(reduce, closing bool) (m motion) {
		pref := "no-preference"
		if reduce {
			pref = "reduce"
		}
		ctx, cancel := axetest.NewTab(t, browser)
		defer cancel()
		var raw string
		actions := []chromedp.Action{
			page.BringToFront(), chromedp.EmulateViewport(390, 800),
			emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-reduced-motion", Value: pref}}),
			chromedp.Navigate(srv.URL + "/"), chromedp.Poll(`!!window.__gofastr`, nil), toggle,
		}
		if closing {
			actions = append(actions, settled, toggle)
		}
		if err := chromedp.Run(ctx, append(actions, chromedp.Evaluate(probe, &raw))...); err != nil {
			t.Fatalf("chromedp: %v", err)
		}
		if err := json.Unmarshal([]byte(raw), &m); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		return m
	}
	t.Run("menu-animates-open", func(t *testing.T) {
		if m := runMotion(false, false); m.Longest < 300 || !slices.Contains(m.Props, "clip-path") {
			t.Errorf("open motion: longest=%v props=%v", m.Longest, m.Props)
		}
	})
	t.Run("menu-animates-closed", func(t *testing.T) {
		if m := runMotion(false, true); !m.Drawn || !slices.Contains(m.Props, "clip-path") {
			t.Errorf("close motion: drawn=%v props=%v", m.Drawn, m.Props)
		}
	})
	t.Run("menu-still-under-reduced-motion", func(t *testing.T) {
		if m := runMotion(true, false); m.Longest != 0 {
			t.Errorf("reduced motion ran %vms", m.Longest)
		}
	})
	t.Run("pinned", func(t *testing.T) {
		if g := at(1280, chromedp.Evaluate(`window.scrollTo(0, 1200)`, nil), chromedp.Poll(`scrollY >= 1200`, nil)); !near(g.Header[1], 0) {
			t.Errorf("bar not pinned after scroll: y=%v", g.Header[1])
		}
	})
}
