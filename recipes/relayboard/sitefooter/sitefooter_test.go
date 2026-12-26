package sitefooter_test

import (
	"strings"
	"testing"

	"github.com/DonaldMurillo/gofastr-plugins/recipes/relayboard/sitefooter"
)

func full() sitefooter.Config {
	return sitefooter.Config{
		Name:    "Example",
		Tagline: "One line about the app.",
		Columns: []sitefooter.Column{
			{Title: "Product", Links: []sitefooter.Link{{Label: "Overview", Href: "/"}}},
			{Title: "Company", Links: []sitefooter.Link{{Label: "About", Href: "/about"}}},
		},
		Note: "© 2026 Example",
	}
}

func TestRenderFooterLandmarks(t *testing.T) {
	html := string(sitefooter.Render(full()))
	for _, want := range []string{
		"<footer", `role="contentinfo"`, `data-cui-scope="sitefooter"`,
		`class="inner"`, `class="top"`, `class="columns"`, `class="note"`,
		`class="brand"`, `href="/"`, "Example", `class="title"`, "Product", `class="links"`, `href="/about"`, "© 2026 Example",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %q:\n%s", want, html)
		}
	}
}

func TestRenderTaglineAndNoteOptional(t *testing.T) {
	cfg := full()
	cfg.Tagline, cfg.Note = "", ""
	without := string(sitefooter.Render(cfg))
	for _, banned := range []string{`class="tagline"`, `class="note"`, "One line about the app.", "© 2026"} {
		if strings.Contains(without, banned) {
			t.Errorf("unexpected %q:\n%s", banned, without)
		}
	}
	with := string(sitefooter.Render(full()))
	for _, want := range []string{`class="tagline"`, "One line about the app.", `class="note"`} {
		if !strings.Contains(with, want) {
			t.Errorf("missing %q:\n%s", want, with)
		}
	}
}
