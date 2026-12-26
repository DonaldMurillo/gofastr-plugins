//go:build chromium

package sitefooter_test

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http/httptest"
	"testing"

	"github.com/DonaldMurillo/gofastr-plugins/recipes/relayboard/sitefooter"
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
	ViewW, ScrollW, BorderW                               float64
	Inner, Brand, Note, Lead, Columns, Col1, Col2, Column []float64
	Border                                                string
}

func TestFooterLayoutPromises(t *testing.T) {
	paras := make([]render.HTML, 20)
	for i := range paras {
		paras[i] = html.Paragraph(html.TextConfig{}, render.Text(fmt.Sprintf("Paragraph %d of a page.", i)))
	}
	columns := make([]sitefooter.Column, 2)
	for i := range columns {
		links := make([]sitefooter.Link, 4)
		for j := range links {
			links[j] = sitefooter.Link{Label: fmt.Sprintf("Link %d", j+1), Href: "/"}
		}
		columns[i] = sitefooter.Column{Title: fmt.Sprintf("Column %d", i+1), Links: links}
	}
	pageHTML := ui.Stack(ui.StackConfig{Screen: true, Gap: ui.GapNone},
		html.Main(html.MainConfig{}, ui.Container(ui.ContainerConfig{Width: ui.ContainerPage}, render.Join(paras...))),
		sitefooter.Render(sitefooter.Config{Name: "Example", Tagline: "One line about the app.", Columns: columns, Note: "© 2026 Example"}),
	)
	site := app.NewApp("Footer")
	site.WithTheme(theme.Default())
	site.RegisterScreen(app.NewScreen("/", app.NewStaticComponent(pageHTML)), nil)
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
const f='[data-cui-scope="sitefooter"]';const cs=getComputedStyle(document.querySelector(f));
return JSON.stringify({ViewW:innerWidth,ScrollW:document.documentElement.scrollWidth,
Inner:r(f+' .inner'),Brand:r(f+' .brand'),Note:r(f+' .note'),
Lead:r(f+' .top > div:first-child'),Columns:r(f+' .columns'),
Col1:r(f+' .columns > div:nth-child(1)'),Col2:r(f+' .columns > div:nth-child(2)'),
Column:r('main p'),Border:cs.borderTopColor,BorderW:parseFloat(cs.borderTopWidth)})})()`
	at := func(width int64, scheme string) (g geometry) {
		t.Helper()
		ctx, cancel := axetest.NewTab(t, browser)
		defer cancel()
		actions := []chromedp.Action{page.BringToFront(), chromedp.EmulateViewport(width, 800), chromedp.Navigate(srv.URL + "/"), chromedp.Poll(`!!window.__gofastr`, nil)}
		if scheme != "" {
			actions = append(actions, axetest.Prepare(scheme))
		}
		var raw string
		if err := chromedp.Run(ctx, append(actions, chromedp.Evaluate(measure, &raw))...); err != nil {
			t.Fatalf("chromedp at %d: %v", width, err)
		}
		if err := json.Unmarshal([]byte(raw), &g); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		return g
	}
	shown := func(b []float64) bool { return b != nil && b[2] > 0 && b[3] > 0 }
	near := func(a, b float64) bool { return math.Abs(a-b) <= 1 }

	t.Run("columns-beside-lead", func(t *testing.T) {
		g := at(1280, "")
		if !shown(g.Col1) || !shown(g.Col2) || !near(g.Col1[1], g.Col2[1]) || g.Col1[0]+g.Col1[2] > g.Col2[0] || !shown(g.Lead) || g.Lead[0]+g.Lead[2] > g.Columns[0] {
			t.Errorf("wide layout mismatch: lead=%v cols=%v col1=%v col2=%v", g.Lead, g.Columns, g.Col1, g.Col2)
		}
	})
	t.Run("on-the-page-column", func(t *testing.T) {
		if g := at(1440, ""); !near(g.Brand[0], g.Column[0]) || !near(g.Note[0]+g.Note[2], g.Column[0]+g.Column[2]) {
			t.Errorf("column alignment mismatch: col=%v brand=%v note=%v", g.Column, g.Brand, g.Note)
		}
	})
	t.Run("phone-stacks-and-fits", func(t *testing.T) {
		if g := at(375, ""); g.ScrollW > g.ViewW+1 || !near(g.Lead[0], g.Columns[0]) || g.Columns[1] < g.Lead[1]+g.Lead[3] {
			t.Errorf("phone layout mismatch: scroll=%v/%v lead=%v cols=%v", g.ScrollW, g.ViewW, g.Lead, g.Columns)
		}
	})
	t.Run("light-and-dark", func(t *testing.T) {
		light, dark := at(1280, "light"), at(1280, "dark")
		if light.Border == dark.Border || light.BorderW != 1 || dark.BorderW != 1 {
			t.Errorf("border mismatch: light=%q(%v) dark=%q(%v)", light.Border, light.BorderW, dark.Border, dark.BorderW)
		}
		for name, g := range map[string]geometry{"light": light, "dark": dark} {
			if !near(g.Col1[1], g.Col2[1]) || g.Col1[0]+g.Col1[2] > g.Col2[0] || !near(g.Brand[0], g.Column[0]) {
				t.Errorf("%s layout mismatch: col=%v brand=%v col1=%v col2=%v", name, g.Column, g.Brand, g.Col1, g.Col2)
			}
		}
	})
}
