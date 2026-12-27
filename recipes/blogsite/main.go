// Command blogsite is the static markdown blog recipe (embedded content, no DB, no plugins).
package main

import (
	"embed"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/DonaldMurillo/gofastr-plugins/recipes/blogsite/docpage"
	"github.com/DonaldMurillo/gofastr-plugins/recipes/blogsite/siteheader"
	appui "github.com/DonaldMurillo/gofastr/core-ui/app"
	"github.com/DonaldMurillo/gofastr/framework"
	uitheme "github.com/DonaldMurillo/gofastr/framework/ui/theme"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
)

const recipeSourceURL = "https://github.com/DonaldMurillo/gofastr-plugins/tree/main/recipes/blogsite"

//go:embed content
var contentFS embed.FS

func newApp(now time.Time) (*framework.App, *Site, error) {
	content, err := fs.Sub(contentFS, "content")
	if err != nil {
		return nil, nil, fmt.Errorf("blogsite: opening embedded content: %w", err)
	}
	site, err := Load(content, now)
	if err != nil {
		return nil, nil, err
	}
	uiApp := appui.NewApp(siteName)
	uiApp.WithTheme(uitheme.Default().Extend(siteheader.Tokens, docpage.Tokens))
	layout := newLayout(site)
	uiApp.SetDefaultLayout(layout)
	registerScreens(site, uiApp, layout)

	host := uihost.New(uiApp,
		uihost.WithDescription(tagline),
		uihost.WithNotFoundScreen(&notFoundScreen{site: site}),
		uihost.WithSitemap(uihost.SitemapConfig{BaseURL: siteOrigin(), LastMod: site.Posts[0].Date, ExcludePaths: []string{"/search"}}),
		uihost.WithRobots(uihost.RobotsConfig{Disallow: []string{"/search"}}),
		uihost.WithOpenGraph(uihost.OG{Title: siteName, Description: tagline, Type: "website"}),
	)
	app := framework.NewUIHostApp(host, framework.WithConfig(framework.AppConfig{Name: "blogsite"}))
	if err := app.InitPlugins(); err != nil {
		return nil, nil, err
	}
	registerFeeds(site, app.Router())
	return app, site, nil
}

func siteOrigin() string {
	if v := os.Getenv("SITE_URL"); v != "" {
		return v
	}
	return "http://localhost:8080"
}

func main() {
	app, site, err := newApp(time.Now())
	if err != nil {
		log.Fatal(err)
	}
	addr := ":0"
	if p := os.Getenv("PORT"); p != "" {
		addr = ":" + p
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatalf("listen: %v", err)
	}
	log.Printf("blogsite: %d posts, %d tags, %d pages", len(site.Posts), len(site.Tags), len(site.Pages))
	fmt.Printf("blogsite listening on http://localhost:%d/\n", ln.Addr().(*net.TCPAddr).Port)
	log.Fatal(http.Serve(ln, app.Router()))
}
