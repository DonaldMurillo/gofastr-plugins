// Command blogapp is the SQLite-backed authored blog recipe using the richtext plugin.
package main

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"strings"

	"github.com/DonaldMurillo/gofastr-plugins/recipes/blogapp/siteheader"
	"github.com/DonaldMurillo/gofastr-plugins/richtext"
	"github.com/DonaldMurillo/gofastr-plugins/richtext/ssr"
	appui "github.com/DonaldMurillo/gofastr/core-ui/app"
	"github.com/DonaldMurillo/gofastr/core/textsafe"
	"github.com/DonaldMurillo/gofastr/framework"
	uitheme "github.com/DonaldMurillo/gofastr/framework/ui/theme"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
	_ "github.com/DonaldMurillo/gofastr/sqlite/stdlib"
)

type app struct {
	store    *Store
	sessions *sessions
}

func openDB() (*sql.DB, error) {
	if path := os.Getenv("BLOG_DB"); path != "" {
		return sql.Open("sqlite3", path)
	}
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

func newApp(db *sql.DB) (*framework.App, *app, error) {
	store, err := NewStore(db)
	if err != nil {
		return nil, nil, err
	}
	a := &app{store: store, sessions: newSessions()}

	uiApp := appui.NewApp(siteName)
	uiApp.WithTheme(uitheme.Default().Extend(siteheader.Tokens))
	layout := a.newLayout()
	uiApp.SetDefaultLayout(layout)
	a.registerPublicScreens(uiApp, layout)
	a.registerAdminScreens(uiApp, layout)

	host := uihost.New(uiApp,
		richtext.UIHostOption(),
		uihost.WithDescription(tagline),
		uihost.WithNotFoundScreen(&notFoundScreen{app: a}),
		uihost.WithCustomCSS(ssr.ReadCSS()),
		uihost.WithOpenGraph(uihost.OG{Title: siteName, Description: tagline, Type: "website"}),
	)
	fw := framework.NewUIHostApp(host, framework.WithDB(db), framework.WithConfig(framework.AppConfig{Name: "blogapp"}))
	fw.Use(a.sessionMiddleware, a.gateAdminScreens)
	fw.RegisterPlugin(richtext.New(richtext.WithSaveHandler(a.savePostBody), richtext.WithUploadHandler(a.uploadImage)))
	if err := fw.InitPlugins(); err != nil {
		return nil, nil, err
	}
	a.registerRoutes(fw.Router())
	if err := a.seedIfEmpty(); err != nil {
		return nil, nil, err
	}
	return fw, a, nil
}

var errNotAdmin = errors.New("blogapp: not signed in")

func (a *app) savePostBody(ctx context.Context, req richtext.SaveRequest) error {
	if !isAdmin(ctx) {
		return errNotAdmin
	}
	if err := a.store.UpdateBody(req.DocID, req.DocJSON, req.Markdown); err != nil {
		if errors.Is(err, ErrNotFound) {
			return fmt.Errorf("post %s no longer exists: %w", req.DocID, richtext.ErrConflict)
		}
		return err
	}
	return nil
}

func (a *app) uploadImage(ctx context.Context, req richtext.UploadRequest) (richtext.UploadResult, error) {
	if !isAdmin(ctx) {
		return richtext.UploadResult{}, errNotAdmin
	}
	data := base64.StdEncoding.EncodeToString(req.Bytes)
	if !textsafe.Storable(req.Type) || !textsafe.Storable(req.Name) || !textsafe.Storable(data) {
		return richtext.UploadResult{}, ErrNotStorable
	}
	id, err := a.store.PutImage(&Image{Mime: req.Type, Name: req.Name, Data: data})
	if err != nil {
		return richtext.UploadResult{}, err
	}
	return richtext.UploadResult{URL: "/uploads/" + id}, nil
}

func (a *app) registerRoutes(rt interface {
	Get(string, http.Handler)
	Post(string, http.Handler)
}) {
	rt.Get("/feed.xml", http.HandlerFunc(a.handleFeed))
	rt.Get("/sitemap.xml", http.HandlerFunc(a.handleSitemap))
	rt.Get("/robots.txt", http.HandlerFunc(a.handleRobots))
	rt.Get("/uploads/{id}", http.HandlerFunc(a.handleImage))
	rt.Post("/admin/login/submit", http.HandlerFunc(a.handleLogin))
	rt.Get("/admin/logout", http.HandlerFunc(a.handleLogout))
	rt.Post("/admin/posts/new", requireAdmin(http.HandlerFunc(a.handleNewPost)))
	rt.Post("/admin/posts/{id}", requireAdmin(http.HandlerFunc(a.handleSavePost)))
	rt.Post("/admin/posts/{id}/status", requireAdmin(http.HandlerFunc(a.handleSetStatus)))
	rt.Post("/admin/posts/{id}/delete", requireAdmin(http.HandlerFunc(a.handleDeletePost)))
}

func (a *app) handleImage(w http.ResponseWriter, r *http.Request) {
	img, err := a.store.Image(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	raw, err := base64.StdEncoding.DecodeString(img.Data)
	if err != nil {
		http.Error(w, "corrupt image", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", img.Mime)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Write(raw)
}

func (a *app) gateAdminScreens(next http.Handler) http.Handler {
	open := map[string]bool{"/admin/login": true, "/admin/login/submit": true, "/admin/logout": true}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.URL.Path == "/admin" || strings.HasPrefix(r.URL.Path, "/admin/")) && !open[r.URL.Path] {
			requireAdmin(next).ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func main() {
	db, err := openDB()
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer db.Close()
	fw, a, err := newApp(db)
	if err != nil {
		log.Fatalf("newApp: %v", err)
	}
	addr := ":0"
	if p := os.Getenv("PORT"); p != "" {
		addr = ":" + p
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatalf("listen: %v", err)
	}
	posts, err := a.store.All()
	if err != nil {
		log.Fatalf("read posts: %v", err)
	}
	log.Printf("blogapp: %d posts in the database; sign in at /admin/login (password %q)", len(posts), adminPassword())
	fmt.Printf("blogapp listening on http://localhost:%d/\n", ln.Addr().(*net.TCPAddr).Port)
	log.Fatal(http.Serve(ln, fw.Router()))
}
