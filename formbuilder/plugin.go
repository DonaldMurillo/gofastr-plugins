// Package formbuilder is the GoFastr form-builder plugin: designs a data-only
// formbuilder-v1 schema inside a sandboxed iframe, rendered via ui.Form and
// enforced server-side.
package formbuilder

import (
	"context"
	"net/http"
	"slices"
	"sync"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
)

const (
	Name             = "formbuilder"
	Version          = "0.1.0"
	RoutePrefix      = "/__gofastr/plugin/formbuilder"
	BuilderHTMLURL   = RoutePrefix + "/builder.html"
	BuilderJSURL     = RoutePrefix + "/builder.js"
	BuilderCSSURL    = RoutePrefix + "/builder.css"
	AdapterScriptURL = RoutePrefix + "/adapter.js"
	SaveURL          = RoutePrefix + "/save"
	DemoURL          = "/formbuilder"
	LiveURL          = "/formbuilder/live"
	SchemaVersion    = "formbuilder-v1"

	defaultDocID     = "demo"
	defaultDocField  = "formbuilder_doc"
	defaultMinHeight = "560px"
)

func DefaultCapabilities() []string { return []string{"document:read", "document:write", "theme:read"} }

type SaveRequest struct {
	DocID         string
	Doc           Doc
	DocJSON       string
	SchemaVersion string
}

type Plugin struct {
	capabilities []string
	manifest     pluginhost.Manifest
	devGrantAll  bool
	withDemoPage bool
	demoRoute    string
	demoDoc      *Doc
	saveHandler  func(ctx context.Context, req SaveRequest) error

	mu   sync.RWMutex
	docs map[string]string
}

type Option func(*Plugin)

func WithSaveHandler(fn func(ctx context.Context, req SaveRequest) error) Option {
	return func(p *Plugin) { p.saveHandler = fn }
}
func WithDemoDoc(doc Doc) Option { return func(p *Plugin) { d := doc; p.demoDoc = &d } }
func WithDevGrantAll() Option    { return func(p *Plugin) { p.devGrantAll = true } }
func WithCapabilities(c ...string) Option {
	return func(p *Plugin) { p.capabilities = slices.Clone(c) }
}
func WithDemoPage() Option             { return func(p *Plugin) { p.withDemoPage = true } }
func WithDemoRoute(path string) Option { return func(p *Plugin) { p.demoRoute = path } }

func New(opts ...Option) *Plugin {
	p := &Plugin{
		capabilities: DefaultCapabilities(),
		docs:         make(map[string]string),
		manifest: pluginhost.Manifest{
			Entry:        BuilderHTMLURL,
			Isolation:    pluginhost.IsolationSandboxOpaque,
			Sandbox:      []string{pluginhost.DefaultSandbox},
			Capabilities: DefaultCapabilities(),
			MinHeight:    defaultMinHeight,
			Schema:       SchemaVersion,
			Title:        "Form builder",
		},
	}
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
	if p.demoDoc == nil {
		p.demoDoc = &defaultDemoDoc
	}
	p.manifest.Capabilities = p.capabilities
	if err := p.manifest.Validate(); err != nil {
		panic("formbuilder: invalid manifest: " + err.Error())
	}
	return p
}

func (p *Plugin) Name() string                  { return Name }
func (p *Plugin) Manifest() pluginhost.Manifest { return p.manifest }
func (p *Plugin) Capabilities() []string        { return slices.Clone(p.capabilities) }

func (p *Plugin) Init(app *framework.App) error {
	rt := app.Router()
	pluginhost.RegisterBrokerRoute(rt)

	srv := pluginhost.NewAssetServer(framedAssets(), RoutePrefix, []pluginhost.AssetSpec{
		{Name: "builder.html", ContentType: "text/html; charset=utf-8", Framed: true},
		{Name: "builder.js", ContentType: "text/javascript; charset=utf-8", Framed: true},
		{Name: "builder.css", ContentType: "text/css; charset=utf-8", Framed: true},
	})
	srv.AddBytes(AdapterScriptURL, "text/javascript; charset=utf-8", false, adapterJSBytes)
	srv.Register(rt)

	rt.Post(SaveURL, http.HandlerFunc(p.handleSave))

	if p.withDemoPage {
		demoRoute := p.demoRoute
		if demoRoute == "" {
			demoRoute = DemoURL
		}
		const demoCSP = "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; frame-src 'self'; frame-ancestors 'self'; base-uri 'self'"
		rt.Get(demoRoute, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Security-Policy", demoCSP)
			render.RespondHTML(w, p.renderDemo(r))
		}))
		rt.Get(LiveURL, http.HandlerFunc(p.handleLive))
		rt.Post(LiveURL, http.HandlerFunc(p.handleLive))
	}
	return nil
}

func (p *Plugin) LoadDoc(_ context.Context, docID string) (string, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	d, ok := p.docs[docID]
	return d, ok
}

func (p *Plugin) allow(r *http.Request, capability string) bool {
	return p.devGrantAll || pluginhost.Allow(r.Context(), p.capabilities, capability)
}

func (p *Plugin) memSave(_ context.Context, req SaveRequest) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.docs[req.DocID] = req.DocJSON
	return nil
}

func UIHostOption() uihost.Option {
	return uihost.WithExtraScripts(pluginhost.BrokerScriptURL, AdapterScriptURL)
}

type MountConfig struct {
	DocID, Field, Doc, MinHeight string
}

func Mount(cfg MountConfig) render.HTML {
	field := cfg.Field
	if field == "" {
		field = defaultDocField
	}
	return pluginhost.MountMarker(pluginhost.MountConfig{
		Plugin:     Name,
		DocID:      cfg.DocID,
		MinHeight:  cfg.MinHeight,
		Doc:        cfg.Doc,
		Attributes: []pluginhost.Attribute{{Name: "data-fui-plugin-field", Value: field}},
		Fields:     []pluginhost.Field{{Name: field}},
	})
}
