package siteheader_test

import (
	"strings"
	"testing"

	"github.com/DonaldMurillo/gofastr-plugins/recipes/relayboard/siteheader"
	"github.com/DonaldMurillo/gofastr/core/render"
)

const testMark = `<svg width="24" height="24" viewBox="0 0 24 24" aria-hidden="true"><circle cx="12" cy="12" r="10" fill="currentColor"/></svg>`

func full() siteheader.Config {
	return siteheader.Config{
		Name: "Example",
		Mark: render.Raw(testMark),
		Links: []siteheader.Link{
			{Label: "Overview", Href: "/"},
			{Label: "Help", Href: "/help", Section: true},
		},
		CTA:     siteheader.Link{Label: "Get started", Href: "/pricing"},
		Actions: render.Raw(`<button type="button" data-test-action>Toggle theme</button>`),
	}
}

func assertSubstrings(t *testing.T, html string, want bool, subs ...string) {
	t.Helper()
	for _, s := range subs {
		if strings.Contains(html, s) != want {
			t.Errorf("contains(%q) = %v, want %v:\n%s", s, !want, want, html)
		}
	}
}

func TestRenderBarLandmarks(t *testing.T) {
	assertSubstrings(t, string(siteheader.Render(full())), true,
		"<header", `role="banner"`, `data-cui-scope="siteheader"`,
		`class="bar"`, `class="brand"`, `class="links"`, `class="end"`,
		`aria-label="Primary"`, `href="/"`, "Example", `data-test-action`)
}

func TestRenderMarkOptional(t *testing.T) {
	with := string(siteheader.Render(full()))
	if i, j := strings.Index(with, `class="mark"`), strings.Index(with, "Example"); i < 0 || i > j {
		t.Errorf("Mark should precede Name:\n%s", with)
	}
	cfg := full()
	cfg.Mark = ""
	without := string(siteheader.Render(cfg))
	assertSubstrings(t, without, false, `class="mark"`)
	assertSubstrings(t, without, true, "Example")
}

func TestRenderSectionLinkMarking(t *testing.T) {
	html := string(siteheader.Render(full()))
	if i := strings.Index(html, `href="/help"`); i < 0 || !strings.Contains(html[:i], "data-cui-match-prefix") {
		t.Errorf("section link missing data-cui-match-prefix before href:\n%s", html)
	}
	if n := strings.Count(html, "data-cui-match-prefix"); n != 2 {
		t.Errorf("found %d data-cui-match-prefix markers, want 2", n)
	}
}

func TestRenderCTAOptional(t *testing.T) {
	tokens := []string{`class="bar-cta"`, `class="panel-cta"`, "Get started"}
	assertSubstrings(t, string(siteheader.Render(full())), true, tokens...)
	cfg := full()
	cfg.CTA = siteheader.Link{}
	assertSubstrings(t, string(siteheader.Render(cfg)), false, tokens...)
}

func TestRenderPhoneMenu(t *testing.T) {
	assertSubstrings(t, string(siteheader.Render(full())), true,
		"<details", `class="menu"`, "<summary", `class="toggle"`, `class="panel"`, `class="panel-links"`)
	cfg := full()
	cfg.Links, cfg.CTA = nil, siteheader.Link{}
	assertSubstrings(t, string(siteheader.Render(cfg)), false, "<details")
}
