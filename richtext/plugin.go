package richtext

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr-plugins/richtext/ssr"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
)

const (
	Name             = "richtext"
	Version          = "0.1.0-phase0"
	RoutePrefix      = "/__gofastr/plugin/richtext"
	EditorHTMLURL    = RoutePrefix + "/editor.html"
	EditorJSURL      = RoutePrefix + "/editor.js"
	EditorCSSURL     = RoutePrefix + "/editor.css"
	BrokerScriptURL  = RoutePrefix + "/broker.js"
	SaveURL          = RoutePrefix + "/save"
	UploadURL        = RoutePrefix + "/upload"
	ReadURL          = RoutePrefix + "/read"
	DemoURL          = "/"
	InlineJSURL      = RoutePrefix + "/editor-inline.js"
	ScopedCSSURL     = RoutePrefix + "/editor-scoped.css"
	TrustedDemoURL   = RoutePrefix + "/trusted"
	SchemaVersion    = "richtext-v1"
	defaultDocID     = "demo"
	defaultJSONField = "body_json"
	defaultMDField   = "body_md"
	defaultMinHeight = "240px"
)

func DefaultCapabilities() []string {
	return []string{"document:read", "document:write", "upload:images", "theme:read"}
}

type savedDoc struct{ JSON, MD string }

type Plugin struct {
	devGrantAll   bool
	withDemoPage  bool
	demoRoute     string
	trustedMount  bool
	capabilities  []string
	saveHandler   func(ctx context.Context, req SaveRequest) error
	uploadHandler func(ctx context.Context, req UploadRequest) (UploadResult, error)
	mu            sync.RWMutex
	docs          map[string]savedDoc
}

type Option func(*Plugin)

func WithDevGrantAll() Option { return func(p *Plugin) { p.devGrantAll = true } }
func WithCapabilities(c ...string) Option {
	return func(p *Plugin) { p.capabilities = slices.Clone(c) }
}
func WithDemoPage() Option             { return func(p *Plugin) { p.withDemoPage = true } }
func WithDemoRoute(path string) Option { return func(p *Plugin) { p.demoRoute = path } }
func WithTrustedMount() Option         { return func(p *Plugin) { p.trustedMount = true } }
func WithSaveHandler(fn func(ctx context.Context, req SaveRequest) error) Option {
	return func(p *Plugin) { p.saveHandler = fn }
}
func WithUploadHandler(fn func(ctx context.Context, req UploadRequest) (UploadResult, error)) Option {
	return func(p *Plugin) { p.uploadHandler = fn }
}

func New(opts ...Option) *Plugin {
	p := &Plugin{capabilities: DefaultCapabilities(), docs: make(map[string]savedDoc)}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	if len(p.capabilities) == 0 {
		p.capabilities = DefaultCapabilities()
	}
	if p.saveHandler == nil {
		p.saveHandler = p.memSave
	}
	if p.uploadHandler == nil {
		p.uploadHandler = p.memUpload
	}
	return p
}

func (p *Plugin) Name() string           { return Name }
func (p *Plugin) Capabilities() []string { return slices.Clone(p.capabilities) }

func (p *Plugin) Init(app *framework.App) error {
	rt := app.Router()
	pluginhost.RegisterBrokerRoute(rt)

	specs := []pluginhost.AssetSpec{
		{Name: "editor.html", ContentType: "text/html; charset=utf-8", Framed: true},
		{Name: "editor.js", ContentType: "text/javascript; charset=utf-8", Framed: true},
		{Name: "editor.css", ContentType: "text/css; charset=utf-8", Framed: true},
	}
	if p.trustedMount {
		specs = append(specs,
			pluginhost.AssetSpec{Name: "editor-inline.js", ContentType: "text/javascript; charset=utf-8"},
			pluginhost.AssetSpec{Name: "editor-scoped.css", ContentType: "text/css; charset=utf-8"},
		)
	}
	srv := pluginhost.NewAssetServer(framedAssets(), RoutePrefix, specs)
	srv.AddBytes(BrokerScriptURL, "text/javascript; charset=utf-8", false, brokerJSBytes)
	srv.Register(rt)

	rt.Post(SaveURL, http.HandlerFunc(p.handleSave))
	rt.Post(UploadURL, http.HandlerFunc(p.handleUpload))
	rt.Get(ReadURL, http.HandlerFunc(p.handleRead))

	if p.withDemoPage {
		demoRoute := p.demoRoute
		if demoRoute == "" {
			demoRoute = DemoURL
		}
		rt.Get(demoRoute, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Security-Policy",
				"default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; frame-src 'self'; frame-ancestors 'self'; base-uri 'self'")
			render.RespondHTML(w, p.renderDemo(r))
		}))
	}
	if p.trustedMount {
		rt.Get(TrustedDemoURL, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Security-Policy",
				"default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; frame-ancestors 'self'; base-uri 'self'")
			render.RespondHTML(w, p.renderTrustedDemo(r))
		}))
	}
	return nil
}

func (p *Plugin) handleRead(w http.ResponseWriter, r *http.Request) {
	if !p.allow(r, "document:read") {
		writeJSONError(w, http.StatusForbidden, "E_CAPABILITY_DENIED", "")
		return
	}
	docID := r.URL.Query().Get("doc")
	if docID == "" {
		docID = defaultDocID
	}
	docJSON, ok := p.LoadDoc(r.Context(), docID)
	if !ok {
		http.NotFound(w, r)
		return
	}
	body, err := ssr.RenderJSON(docJSON)
	if err != nil {
		http.Error(w, "read-view render error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Security-Policy",
		"default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; frame-ancestors 'self'; base-uri 'self'")
	render.RespondHTML(w, p.renderReadPage(r, body))
}

func (p *Plugin) LoadDoc(_ context.Context, docID string) (string, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	d, found := p.docs[docID]
	if !found || strings.TrimSpace(d.JSON) == "" {
		return "", false
	}
	return d.JSON, true
}

func (p *Plugin) allow(r *http.Request, cap string) bool {
	return p.devGrantAll || pluginhost.Allow(r.Context(), p.capabilities, cap)
}

func (p *Plugin) memSave(_ context.Context, req SaveRequest) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.docs[req.DocID] = savedDoc{JSON: req.DocJSON, MD: req.Markdown}
	return nil
}

func (p *Plugin) memUpload(_ context.Context, req UploadRequest) (UploadResult, error) {
	mime := req.Type
	if mime == "" {
		mime = http.DetectContentType(req.Bytes)
	}
	return UploadResult{URL: "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(req.Bytes)}, nil
}

func UIHostOption() uihost.Option {
	return uihost.WithExtraScripts(pluginhost.BrokerScriptURL, BrokerScriptURL)
}

type MountConfig struct {
	DocID, JSONField, MDField, MinHeight, Doc string
}

func Mount(cfg MountConfig) render.HTML {
	if cfg.DocID == "" {
		cfg.DocID = defaultDocID
	}
	if cfg.JSONField == "" {
		cfg.JSONField = defaultJSONField
	}
	if cfg.MDField == "" {
		cfg.MDField = defaultMDField
	}
	if cfg.MinHeight == "" {
		cfg.MinHeight = defaultMinHeight
	}
	return pluginhost.MountMarker(pluginhost.MountConfig{
		Plugin: Name, DocID: cfg.DocID, MinHeight: cfg.MinHeight, Doc: cfg.Doc,
		Attributes: []pluginhost.Attribute{{Name: "data-fui-plugin-for", Value: cfg.JSONField + "," + cfg.MDField}},
		Fields:     []pluginhost.Field{{Name: cfg.JSONField}, {Name: cfg.MDField}},
	})
}

var ErrConflict = errors.New("richtext: save conflict")

type SaveRequest struct {
	DocID, DocJSON, Markdown, SchemaVersion string
}

type UploadRequest struct {
	Name, Type string
	Bytes      []byte
}

type UploadResult struct {
	URL string
}
