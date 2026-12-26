// Package logstream is the GoFastr log-tail plugin: xterm.js inside an
// opaque-origin sandboxed iframe fed by a host-pushed line source.
package logstream

import (
	"context"
	"net/http"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
)

const (
	Name             = "logstream"
	Version          = "0.1.0"
	RoutePrefix      = "/__gofastr/plugin/logstream"
	TermHTMLURL      = RoutePrefix + "/term.html"
	TermJSURL        = RoutePrefix + "/term.js"
	TermCSSURL       = RoutePrefix + "/term.css"
	AdapterScriptURL = RoutePrefix + "/adapter.js"
	StreamURL        = RoutePrefix + "/stream"
	DemoURL          = "/logstream"
	SchemaVersion    = "logstream-v1"
	CapStreamRead    = "stream:read"

	defaultDocID     = "demo"
	defaultMinHeight = "560px"
)

func DefaultCapabilities() []string { return []string{CapStreamRead, "theme:read"} }

// Line is one log line crossing the stream with ANSI escapes intact.
type Line struct {
	Seq  uint64 `json:"seq"`
	Text string `json:"text"`
}

// SourceFunc pushes log lines with Seq > after to yield until ctx ends or yield errors.
type SourceFunc func(ctx context.Context, after uint64, yield func(Line) error) error

// Plugin implements [framework.Plugin] for the sandboxed log-tail viewer.
type Plugin struct {
	manifest       pluginhost.Manifest
	capabilities   []string
	source         SourceFunc
	devGrantAll    bool
	withDemoPage   bool
	demoRoute      string
	demoControlURL string
}

type Option func(*Plugin)

func WithSource(fn SourceFunc) Option { return func(p *Plugin) { p.source = fn } }
func WithCapabilities(caps ...string) Option {
	return func(p *Plugin) { p.capabilities = append([]string{}, caps...) }
}
func WithDevGrantAll() Option              { return func(p *Plugin) { p.devGrantAll = true } }
func WithDemoPage() Option                 { return func(p *Plugin) { p.withDemoPage = true } }
func WithDemoRoute(path string) Option     { return func(p *Plugin) { p.demoRoute = path } }
func WithDemoControlURL(url string) Option { return func(p *Plugin) { p.demoControlURL = url } }

// New constructs and validates a [Plugin]. Panics if no source is configured.
func New(opts ...Option) *Plugin {
	p := &Plugin{
		capabilities: DefaultCapabilities(),
		manifest: pluginhost.Manifest{
			Entry:     TermHTMLURL,
			Isolation: pluginhost.IsolationSandboxOpaque,
			Sandbox:   []string{pluginhost.DefaultSandbox},
			MinHeight: defaultMinHeight,
			Schema:    SchemaVersion,
			Title:     "Log stream",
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
	if p.source == nil {
		panic("logstream: no source configured — supply WithSource (a log viewer without a line source is a blank rectangle)")
	}
	p.manifest.Capabilities = p.capabilities
	if err := p.manifest.Validate(); err != nil {
		panic("logstream: invalid manifest: " + err.Error())
	}
	return p
}

func (p *Plugin) Name() string                  { return Name }
func (p *Plugin) Manifest() pluginhost.Manifest { return p.manifest }
func (p *Plugin) Capabilities() []string        { return append([]string{}, p.capabilities...) }

// Init registers all asset and stream routes on the app router.
func (p *Plugin) Init(app *framework.App) error {
	rt := app.Router()
	pluginhost.RegisterBrokerRoute(rt)

	srv := pluginhost.NewAssetServer(framedAssets(), RoutePrefix, []pluginhost.AssetSpec{
		{Name: "term.html", ContentType: "text/html; charset=utf-8", Framed: true},
		{Name: "term.js", ContentType: "text/javascript; charset=utf-8", Framed: true},
		{Name: "term.css", ContentType: "text/css; charset=utf-8", Framed: true},
	})
	srv.AddBytes(AdapterScriptURL, "text/javascript; charset=utf-8", false, adapterJSBytes)
	srv.Register(rt)

	rt.Get(StreamURL, http.HandlerFunc(p.handleStream))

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
	return nil
}

func (p *Plugin) allow(r *http.Request, capability string) bool {
	return p.devGrantAll || pluginhost.Allow(r.Context(), p.capabilities, capability)
}

func UIHostOption() uihost.Option {
	return uihost.WithExtraScripts(pluginhost.BrokerScriptURL, AdapterScriptURL)
}

// MountConfig configures [Mount].
type MountConfig struct {
	DocID        string
	MinHeight    string
	Capabilities string
}

// Mount renders the logstream plugin mount marker.
func Mount(cfg MountConfig) render.HTML {
	if cfg.DocID == "" {
		cfg.DocID = defaultDocID
	}
	if cfg.MinHeight == "" {
		cfg.MinHeight = defaultMinHeight
	}
	return pluginhost.MountMarker(pluginhost.MountConfig{
		Plugin:       Name,
		DocID:        cfg.DocID,
		MinHeight:    cfg.MinHeight,
		Capabilities: cfg.Capabilities,
	})
}
