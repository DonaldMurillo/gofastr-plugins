// Package chart is the chart plugin: one canonical chart-v1 spec rendered both
// server-side (chart/ssr) and interactively in an opaque sandboxed iframe.
package chart

import (
	"context"
	"net/http"
	"sync"

	"github.com/DonaldMurillo/gofastr-plugins/chart/ssr"
	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
)

const (
	Name             = "chart"
	Version          = "0.1.0"
	RoutePrefix      = "/__gofastr/plugin/chart"
	ChartHTMLURL     = RoutePrefix + "/chart.html"
	ChartJSURL       = RoutePrefix + "/chart.js"
	ChartCSSURL      = RoutePrefix + "/chart.css"
	AdapterScriptURL = RoutePrefix + "/adapter.js"
	SaveURL          = RoutePrefix + "/save"
	DemoURL          = "/chart"
	SchemaVersion    = ssr.SchemaVersion

	defaultDocID     = "demo"
	defaultSpecField = "chart_spec"
	defaultMinHeight = "360px"
)

func DefaultCapabilities() []string { return []string{"document:read", "document:write", "theme:read"} }

type savedDoc struct{ Spec []byte }

// Plugin implements [framework.Plugin] for the chart plugin.
type Plugin struct {
	devGrantAll  bool
	withDemoPage bool
	capabilities []string
	saveHandler  func(ctx context.Context, req SaveRequest) error
	manifest     pluginhost.Manifest
	mu           sync.RWMutex
	docs         map[string]savedDoc
}

type Option func(*Plugin)

func WithDevGrantAll() Option { return func(p *Plugin) { p.devGrantAll = true } }
func WithCapabilities(caps ...string) Option {
	return func(p *Plugin) { p.capabilities = append([]string{}, caps...) }
}
func WithDemoPage() Option { return func(p *Plugin) { p.withDemoPage = true } }
func WithSaveHandler(fn func(ctx context.Context, req SaveRequest) error) Option {
	return func(p *Plugin) { p.saveHandler = fn }
}

func New(opts ...Option) *Plugin {
	p := &Plugin{
		capabilities: DefaultCapabilities(),
		docs:         map[string]savedDoc{},
		manifest: pluginhost.Manifest{
			Entry:        ChartHTMLURL,
			Isolation:    pluginhost.IsolationSandboxOpaque,
			Sandbox:      []string{pluginhost.DefaultSandbox},
			Capabilities: DefaultCapabilities(),
			MinHeight:    defaultMinHeight,
			Schema:       SchemaVersion,
			Title:        "Chart",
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
	p.manifest.Capabilities = p.capabilities
	if p.saveHandler == nil {
		p.saveHandler = p.memSave
	}
	if err := p.manifest.Validate(); err != nil {
		panic("chart: invalid manifest: " + err.Error())
	}
	return p
}

func (p *Plugin) Name() string                  { return Name }
func (p *Plugin) Manifest() pluginhost.Manifest { return p.manifest }
func (p *Plugin) Capabilities() []string        { return append([]string{}, p.capabilities...) }

func (p *Plugin) Init(app *framework.App) error {
	rt := app.Router()
	pluginhost.RegisterBrokerRoute(rt)
	srv := pluginhost.NewAssetServer(framedAssets(), RoutePrefix, []pluginhost.AssetSpec{
		{Name: "chart.html", ContentType: "text/html; charset=utf-8", Framed: true},
		{Name: "chart.js", ContentType: "text/javascript; charset=utf-8", Framed: true},
		{Name: "chart.css", ContentType: "text/css; charset=utf-8", Framed: true},
	})
	srv.AddBytes(AdapterScriptURL, "text/javascript; charset=utf-8", false, adapterJSBytes)
	srv.Register(rt)
	rt.Post(SaveURL, http.HandlerFunc(p.handleSave))
	if p.withDemoPage {
		rt.Get(DemoURL, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Security-Policy",
				"default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; frame-src 'self'; frame-ancestors 'self'; base-uri 'self'")
			render.RespondHTML(w, p.renderDemo(r))
		}))
	}
	return nil
}

func (p *Plugin) LoadDoc(_ context.Context, docID string) ([]byte, bool) {
	p.mu.RLock()
	d, found := p.docs[docID]
	p.mu.RUnlock()
	if !found {
		return nil, false
	}
	return d.Spec, true
}

func (p *Plugin) allow(r *http.Request, cap string) bool {
	return p.devGrantAll || pluginhost.Allow(r.Context(), p.capabilities, cap)
}

func (p *Plugin) memSave(_ context.Context, req SaveRequest) error {
	p.mu.Lock()
	p.docs[req.DocID] = savedDoc{Spec: req.Spec}
	p.mu.Unlock()
	return nil
}

func UIHostOption() uihost.Option {
	return uihost.WithExtraScripts(pluginhost.BrokerScriptURL, AdapterScriptURL)
}

type MountConfig struct {
	DocID     string
	SpecField string
	MinHeight string
	Spec      []byte
}

func Mount(cfg MountConfig) render.HTML {
	if cfg.DocID == "" {
		cfg.DocID = defaultDocID
	}
	if cfg.SpecField == "" {
		cfg.SpecField = defaultSpecField
	}
	if cfg.MinHeight == "" {
		cfg.MinHeight = defaultMinHeight
	}
	doc := string(cfg.Spec)
	marker := pluginhost.MountMarker(pluginhost.MountConfig{
		Plugin:     Name,
		DocID:      cfg.DocID,
		MinHeight:  cfg.MinHeight,
		Doc:        doc,
		Attributes: []pluginhost.Attribute{{Name: "data-fui-plugin-for", Value: cfg.SpecField}},
		Fields:     []pluginhost.Field{{Name: cfg.SpecField, Value: doc}},
	})
	return render.HTML(`<div class="gofastr-chart-ssr" data-fui-chart-ssr>`+string(ssrNode(cfg.Spec))+`</div>`) + marker
}

func ssrNode(raw []byte) render.HTML {
	if len(raw) == 0 {
		return render.HTML(`<div class="gofastr-chart-empty" role="note">No chart saved yet.</div>`)
	}
	spec, err := ssr.ParseSpec(raw)
	if err != nil {
		return render.HTML(`<div class="gofastr-chart-error" role="alert">Chart spec invalid: ` + string(render.Text(err.Error())) + `</div>`)
	}
	return ssr.Render(spec)
}

type SaveRequest struct {
	DocID         string
	Spec          []byte
	SchemaVersion string
}
