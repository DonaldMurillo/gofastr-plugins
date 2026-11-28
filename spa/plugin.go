// Package spa mounts a trusted single-page application on a GoFastr router.
package spa

import (
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/DonaldMurillo/gofastr/core/static"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/dev"
)

const (
	Name        = "spa"
	RoutePrefix = "/__gofastr/plugin/spa"
)

var mountPath = regexp.MustCompile(`^(/[A-Za-z0-9._~-]+)*$`)

// Plugin serves a built SPA or proxies a running Node server.
type Plugin struct {
	prefix   string
	files    fs.FS
	upstream *string
}

var _ framework.Plugin = (*Plugin)(nil)

// New uses GOFASTR_NODE_DEV_URL during GoFastr development sessions.
// It serves the build filesystem in production.
func New(prefix string, files fs.FS) *Plugin {
	if upstream := os.Getenv("GOFASTR_NODE_DEV_URL"); upstream != "" && dev.Enabled() {
		return Proxy(prefix, upstream)
	}
	return Static(prefix, files)
}

// Static serves a build output directory with index.html at its root. The
// filesystem can come from os.DirFS or fs.Sub on an embedded build. Use an
// empty prefix for RoutePrefix or "/" to serve at the site root.
func Static(prefix string, files fs.FS) *Plugin {
	return &Plugin{prefix: normalizePrefix(prefix), files: files}
}

// Proxy forwards requests, including WebSocket upgrades, to a running Node
// server. upstream must be an HTTP(S) origin. The Node app must be configured
// to serve the same URL prefix. Prefix defaults are the same as for Static.
func Proxy(prefix, upstream string) *Plugin {
	return &Plugin{prefix: normalizePrefix(prefix), upstream: &upstream}
}

func normalizePrefix(prefix string) string {
	if prefix == "" {
		return RoutePrefix
	}
	return strings.TrimSuffix(prefix, "/")
}

func (p *Plugin) Name() string {
	switch p.prefix {
	case RoutePrefix:
		return Name
	case "":
		return Name + ":/"
	default:
		return Name + ":" + p.prefix
	}
}

func (p *Plugin) Init(app *framework.App) error {
	if !mountPath.MatchString(p.prefix) || (p.prefix != "" && path.Clean(p.prefix) != p.prefix) {
		return fmt.Errorf("spa: invalid mount path %q", p.prefix)
	}
	if p.upstream == nil {
		return p.mountStatic(app)
	}
	return p.mountProxy(app)
}

func (p *Plugin) mountStatic(app *framework.App) error {
	if p.files == nil {
		return fmt.Errorf("spa: a build filesystem is required")
	}
	index, err := fs.Stat(p.files, "index.html")
	if err != nil {
		return fmt.Errorf("spa: open build index.html: %w", err)
	}
	if !index.Mode().IsRegular() {
		return fmt.Errorf("spa: build index.html must be a regular file")
	}
	config := static.Config{FS: p.files, Prefix: p.prefix}
	assets := static.Handler(config)
	config.SPA = true
	shell := static.Handler(config)
	p.serveUnmatched(app, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Accept, Sec-Fetch-Mode")
		if isNavigation(r) && !hasAssetExtension(r.URL.Path) {
			shell.ServeHTTP(w, r)
			return
		}
		assets.ServeHTTP(w, r)
	}))
	return nil
}

// Use the router's genuine-miss path so its API 404s and 405s retain priority.
func (p *Plugin) serveUnmatched(app *framework.App, handler http.Handler) {
	apiPrefix := "/" + strings.Trim(app.Config.APIPrefix, "/")
	if apiPrefix == "/" {
		apiPrefix = "/api"
	}
	// Each plugin wraps the root fallback on the supported GoFastr releases.
	// A containing mount yields to more specific mounts regardless of order.
	var nested []string
	for _, registered := range app.Plugins.All() {
		if child, ok := registered.(*Plugin); ok && child != p && strings.HasPrefix(child.prefix, p.prefix+"/") {
			nested = append(nested, child.prefix)
		}
	}
	app.Router().WrapNotFound(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			name := r.URL.Path
			if !underPrefix(name, p.prefix) || underPrefix(name, apiPrefix) ||
				(p.upstream == nil && r.Method != http.MethodGet && r.Method != http.MethodHead) ||
				slices.ContainsFunc(nested, func(prefix string) bool { return underPrefix(name, prefix) }) {
				next.ServeHTTP(w, r)
				return
			}
			if p.prefix != "" && name == p.prefix {
				target := (&url.URL{Path: p.prefix + "/", RawQuery: r.URL.RawQuery, ForceQuery: r.URL.ForceQuery}).String()
				http.Redirect(w, r, target, http.StatusPermanentRedirect)
				return
			}
			handler.ServeHTTP(w, r)
		})
	})
}

func underPrefix(name, prefix string) bool {
	return name == prefix || strings.HasPrefix(name, prefix+"/")
}

func isNavigation(r *http.Request) bool {
	if mode := r.Header.Get("Sec-Fetch-Mode"); mode != "" {
		return mode == "navigate"
	}
	for _, header := range r.Header.Values("Accept") {
		for item := range strings.SplitSeq(header, ",") {
			media, params, err := mime.ParseMediaType(item)
			if err != nil || (media != "text/html" && media != "application/xhtml+xml") {
				continue
			}
			if q, ok := params["q"]; !ok {
				return true
			} else if weight, err := strconv.ParseFloat(q, 64); err == nil && weight > 0 && weight <= 1 {
				return true
			}
		}
	}
	return len(r.Header.Values("Accept")) == 0
}

// Older GoFastr releases fall back to the shell for every missing file.
// Missing bundles and other assets should return a 404 to the client.
func hasAssetExtension(requestPath string) bool {
	ext := strings.ToLower(path.Ext(strings.TrimSuffix(requestPath, "/")))
	switch ext {
	case ".cjs", ".map", ".otf", ".ttf", ".wasm", ".webmanifest", ".woff", ".woff2":
		return true
	default:
		return mime.TypeByExtension(ext) != ""
	}
}

func (p *Plugin) mountProxy(app *framework.App) error {
	upstream, err := url.Parse(*p.upstream)
	if err != nil || (upstream.Scheme != "http" && upstream.Scheme != "https") ||
		upstream.Hostname() == "" || upstream.User != nil || upstream.ForceQuery ||
		upstream.RawQuery != "" || strings.Contains(*p.upstream, "#") ||
		upstream.RawPath != "" || (upstream.Path != "" && upstream.Path != "/") {
		return fmt.Errorf("spa: upstream must be an HTTP(S) origin, such as http://127.0.0.1:5173")
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(req *httputil.ProxyRequest) {
			req.SetURL(upstream)
			req.SetXForwarded()
		},
		ModifyResponse: func(response *http.Response) error {
			rewriteLocation(response.Header, upstream)
			return nil
		},
	}
	p.serveUnmatched(app, proxy)
	return nil
}

func rewriteLocation(header http.Header, upstream *url.URL) {
	location, err := url.Parse(header.Get("Location"))
	if err != nil || location.User != nil || !strings.EqualFold(location.Hostname(), upstream.Hostname()) {
		return
	}
	if location.Scheme == "" {
		location.Scheme = upstream.Scheme
	}
	if location.Scheme != upstream.Scheme || originPort(location) != originPort(upstream) {
		return
	}
	location.Scheme, location.Host = "", ""
	if location.Path == "" {
		location.Path = "/"
	} else if strings.HasPrefix(location.EscapedPath(), "//") {
		// A network-path reference would let the path supply a new host.
		location.Path = "/." + location.Path
		if location.RawPath != "" {
			location.RawPath = "/." + location.RawPath
		}
	}
	header.Set("Location", location.String())
}

func originPort(origin *url.URL) string {
	if port := origin.Port(); port != "" {
		return port
	}
	if origin.Scheme == "https" {
		return "443"
	}
	return "80"
}
