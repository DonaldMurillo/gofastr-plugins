package docpage_test

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/DonaldMurillo/gofastr-plugins/recipes/blogsite/docpage"
	"github.com/DonaldMurillo/gofastr/core-ui/html"
	"github.com/DonaldMurillo/gofastr/core/i18n"
	"github.com/DonaldMurillo/gofastr/core/render"
)

func full() docpage.Config {
	return docpage.Config{
		Nav:    html.Nav(html.NavConfig{Label: "Browse the help"}, html.Link(html.LinkConfig{Href: "/help/getting-started", Text: "Getting started"})),
		Crumbs: html.Nav(html.NavConfig{Label: "Breadcrumb"}, html.Link(html.LinkConfig{Href: "/help", Text: "Help"})),
		Body:   html.Heading(html.HeadingConfig{Level: 1}, render.Text("Getting started")),
		Pager:  docpage.Pager(docpage.PagerConfig{NextHref: "/help/next", NextLabel: "What's next"}),
		Toc:    html.Nav(html.NavConfig{Label: "On this page"}, html.Link(html.LinkConfig{Href: "#first", Text: "First steps"})),
	}
}

func TestRenderPageRegions(t *testing.T) {
	out := string(docpage.Render(full()))
	for _, want := range []string{`data-cui-scope="docpage"`, `class="nav"`, `class="article"`, `class="toc"`, `class="crumbs"`, "Getting started", "On this page"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Index(out, `class="crumbs"`) > strings.Index(out, "<h1") {
		t.Error("crumbs should render above h1")
	}
}

func TestRenderTocRegionCollapse(t *testing.T) {
	if !strings.Contains(string(docpage.Render(full())), "On this page") {
		t.Fatal("filled TOC missing")
	}
	cfg := full()
	cfg.Toc = html.Div(html.DivConfig{}, render.HTML(""))
	if !strings.Contains(string(docpage.Render(cfg)), `<div class="toc"><div></div></div>`) {
		t.Error("empty TOC collapse shape missing")
	}
	cfg = full()
	cfg.Toc = ""
	if !strings.Contains(string(docpage.Render(cfg)), `<div class="toc"></div>`) {
		t.Error("unset TOC empty rail missing")
	}
}

func TestRenderNavRegionEmpty(t *testing.T) {
	cfg := full()
	cfg.Nav = ""
	if !strings.Contains(string(docpage.Render(cfg)), `<div class="nav"></div>`) {
		t.Error("unset nav empty rail missing")
	}
}

func TestEmptyRailSelectorsUseOnlyChild(t *testing.T) {
	src, err := os.ReadFile("docpage.style.css")
	if err != nil {
		t.Fatal(err)
	}
	bare := regexp.MustCompile(`>\s*:empty`)
	for i, line := range strings.Split(string(src), "\n") {
		if bare.MatchString(line) {
			t.Errorf("docpage.style.css:%d uses bare > :empty: %s", i+1, strings.TrimSpace(line))
		}
	}
}

func TestPager(t *testing.T) {
	both := string(docpage.Pager(docpage.PagerConfig{PrevHref: "/help/a", PrevLabel: "Setup", NextHref: "/help/c", NextLabel: "Billing"}))
	for _, want := range []string{`class="pager"`, `aria-label="More posts"`, `class="page"`, `class="page next"`, "Previous", "Next", "Setup", "Billing", `href="/help/a"`, `href="/help/c"`} {
		if !strings.Contains(both, want) {
			t.Errorf("pager missing %q", want)
		}
	}
	custom := string(docpage.Pager(docpage.PagerConfig{PrevHref: "/a", PrevLabel: "A", PrevDir: "Newer", NextHref: "/c", NextLabel: "C", NextDir: "Older"}))
	if !strings.Contains(custom, "Newer") || !strings.Contains(custom, "Older") {
		t.Error("custom direction labels missing")
	}
	if nextOnly := string(docpage.Pager(docpage.PagerConfig{NextHref: "/c", NextLabel: "Billing"})); !strings.Contains(nextOnly, `class="page next"`) || strings.Contains(nextOnly, "Previous") {
		t.Errorf("next-only pager bad: %s", nextOnly)
	}
	if got := string(docpage.Pager(docpage.PagerConfig{})); got != "" {
		t.Errorf("empty pager = %q", got)
	}
}

func TestPagerSpeaksTheLocale(t *testing.T) {
	cat := i18n.NewMapCatalog()
	cat.Set("es", "ui.pagination.previous", i18n.Message{Text: "Anterior"})
	cat.Set("es", "ui.pagination.next", i18n.Message{Text: "Siguiente"})
	cat.Set("es", "blogsite.nav.morePosts", i18n.Message{Text: "Más entradas"})
	ctx := i18n.WithTranslator(i18n.WithContext(context.Background(), i18n.Locale{Tag: "es"}), i18n.NewTranslator(cat, "en"))
	got := string(docpage.Pager(docpage.PagerConfig{Ctx: ctx, PrevHref: "/a", PrevLabel: "A", NextHref: "/c", NextLabel: "C"}))
	for _, want := range []string{"Anterior", "Siguiente", `aria-label="Más entradas"`} {
		if !strings.Contains(got, want) {
			t.Errorf("es pager missing %q", want)
		}
	}
	if en := string(docpage.Pager(docpage.PagerConfig{PrevHref: "/a", PrevLabel: "A"})); !strings.Contains(en, `aria-label="More posts"`) || !strings.Contains(en, "Previous") {
		t.Errorf("en fallback bad: %s", en)
	}
}
