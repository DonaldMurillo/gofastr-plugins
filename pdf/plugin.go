// Package pdf is the GoFastr PDF viewer / editor / redactor plugin.
// Mode (view / annotate / redact) is host-chosen and enforced on both sides;
// bytes cross the postMessage bridge (connect-src 'none' in the frame).
package pdf

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
)

const (
	Name             = "pdf"
	Version          = "0.1.0"
	RoutePrefix      = "/__gofastr/plugin/pdf"
	ViewerHTMLURL    = RoutePrefix + "/viewer.html"
	ViewerJSURL      = RoutePrefix + "/viewer.js"
	ViewerCSSURL     = RoutePrefix + "/viewer.css"
	AdapterScriptURL = RoutePrefix + "/adapter.js"
	ConfigScriptURL  = RoutePrefix + "/config.js"
	SamplePDFURL     = RoutePrefix + "/sample.pdf"
	SaveURL          = RoutePrefix + "/save"
	ExportURL        = RoutePrefix + "/export"
	DocRoute         = RoutePrefix + "/doc/{id}"
	DemoURL          = "/pdf"
	SchemaVersion    = "pdf-v1"
	CapPDFExport     = "pdf:export"

	defaultDocID     = "demo"
	defaultMinHeight = "480px"
	defaultMaxBytes  = int64(32 << 20)
	defaultRedactDPI = 200
	minRedactDPI     = 72
	maxRedactDPI     = 600
)

func DefaultCapabilities() []string {
	return []string{"document:read", "document:write", "theme:read"}
}

// Mode is a host-chosen capability bitmask normalized to ModeRedact ⊇ ModeAnnotate ⊇ ModeView.
type Mode uint8

const (
	ModeView Mode = 1 << iota
	ModeAnnotate
	ModeRedact
)

func (m Mode) String() string {
	switch {
	case m&ModeRedact != 0:
		return "redact"
	case m&ModeAnnotate != 0:
		return "annotate"
	default:
		return "view"
	}
}

func (m Mode) allowsAnnotate() bool { return m&(ModeAnnotate|ModeRedact) != 0 }
func (m Mode) allowsRedact() bool   { return m&ModeRedact != 0 }

func normalizeMode(m Mode) Mode {
	if m == 0 {
		return ModeView
	}
	if m&ModeRedact != 0 {
		m |= ModeAnnotate | ModeView
	}
	if m&ModeAnnotate != 0 {
		m |= ModeView
	}
	return m
}

type frameConfig struct {
	Mode          string `json:"mode"`
	RedactDPI     int    `json:"redactDPI"`
	MaxBytes      int64  `json:"maxBytes"`
	ExportEnabled bool   `json:"exportEnabled"`
	SchemaHash    string `json:"schemaHash"`
}

type savedDoc struct {
	DocJSON string
	Rev     int
}

// Plugin implements [framework.Plugin] for the PDF viewer/editor/redactor.
type Plugin struct {
	manifest      pluginhost.Manifest
	capabilities  []string
	mode          Mode
	maxBytes      int64
	redactDPI     int
	devGrantAll   bool
	withDemoPage  bool
	demoRoute     string
	source        func(ctx context.Context, id string) ([]byte, error)
	saveHandler   func(ctx context.Context, req SaveRequest) error
	exportHandler func(ctx context.Context, req ExportRequest) (string, error)

	mu   sync.Mutex
	docs map[string]savedDoc
}

type Option func(*Plugin)

func WithMode(m Mode) Option       { return func(p *Plugin) { p.mode = normalizeMode(m) } }
func WithMaxBytes(n int64) Option  { return func(p *Plugin) { p.maxBytes = n } }
func WithRedactDPI(dpi int) Option { return func(p *Plugin) { p.redactDPI = dpi } }
func WithDevGrantAll() Option      { return func(p *Plugin) { p.devGrantAll = true } }
func WithDemoPage() Option         { return func(p *Plugin) { p.withDemoPage = true } }
func WithCapabilities(c ...string) Option {
	return func(p *Plugin) { p.capabilities = slices.Clone(c) }
}
func WithSource(fn func(ctx context.Context, id string) ([]byte, error)) Option {
	return func(p *Plugin) { p.source = fn }
}
func WithSaveHandler(fn func(ctx context.Context, req SaveRequest) error) Option {
	return func(p *Plugin) { p.saveHandler = fn }
}
func WithExportHandler(fn func(ctx context.Context, req ExportRequest) (string, error)) Option {
	return func(p *Plugin) { p.exportHandler = fn }
}
func WithDemoRoute(path string) Option {
	return func(p *Plugin) {
		if strings.TrimSpace(path) != "" {
			p.demoRoute = path
		}
	}
}

// New constructs and validates a Plugin.
func New(opts ...Option) *Plugin {
	p := &Plugin{
		capabilities: DefaultCapabilities(),
		mode:         ModeView,
		maxBytes:     defaultMaxBytes,
		redactDPI:    defaultRedactDPI,
		docs:         make(map[string]savedDoc),
		manifest: pluginhost.Manifest{
			Entry:        ViewerHTMLURL,
			Isolation:    pluginhost.IsolationSandboxOpaque,
			Sandbox:      []string{pluginhost.DefaultSandbox},
			Capabilities: DefaultCapabilities(),
			MinHeight:    defaultMinHeight,
			Schema:       SchemaVersion,
			Title:        "PDF viewer",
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
	if p.source == nil {
		p.source = p.defaultSource
	}
	if p.exportHandler != nil && !slices.Contains(p.capabilities, CapPDFExport) {
		p.capabilities = append(p.capabilities, CapPDFExport)
	}
	switch {
	case p.maxBytes <= 0:
		panic("pdf: WithMaxBytes must be positive")
	case p.redactDPI < minRedactDPI || p.redactDPI > maxRedactDPI:
		panic("pdf: WithRedactDPI out of range (72..600)")
	case p.mode.allowsRedact() && !slices.Contains(p.capabilities, CapPDFExport):
		panic("pdf: ModeRedact requires the pdf:export capability — supply WithExportHandler (or WithCapabilities(\"" + CapPDFExport + "\"))")
	}
	p.manifest.Capabilities = p.capabilities
	if err := p.manifest.Validate(); err != nil {
		panic("pdf: invalid manifest: " + err.Error())
	}
	return p
}

func (p *Plugin) Name() string                  { return Name }
func (p *Plugin) Manifest() pluginhost.Manifest { return p.manifest }
func (p *Plugin) Mode() Mode                    { return p.mode }
func (p *Plugin) MaxBytes() int64               { return p.maxBytes }
func (p *Plugin) Capabilities() []string        { return slices.Clone(p.capabilities) }

func (p *Plugin) Init(app *framework.App) error {
	rt := app.Router()
	pluginhost.RegisterBrokerRoute(rt)

	srv := pluginhost.NewAssetServer(framedAssets(), RoutePrefix, []pluginhost.AssetSpec{
		{Name: "viewer.html", ContentType: "text/html; charset=utf-8", Framed: true},
		{Name: "viewer.js", ContentType: "text/javascript; charset=utf-8", Framed: true},
		{Name: "viewer.css", ContentType: "text/css; charset=utf-8", Framed: true},
	})
	srv.AddBytes(AdapterScriptURL, "text/javascript; charset=utf-8", false, adapterJSBytes)
	srv.AddBytes(ConfigScriptURL, "text/javascript; charset=utf-8", false, p.configScriptBytes())
	srv.AddBytes(SamplePDFURL, "application/pdf", false, samplePDFBytes())
	srv.Register(rt)

	rt.Post(SaveURL, http.HandlerFunc(p.handleSave))
	rt.Post(ExportURL, http.HandlerFunc(p.handleExport))
	rt.Get(DocRoute, http.HandlerFunc(p.handleDoc))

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

func (p *Plugin) LoadDoc(_ context.Context, docID string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	d, found := p.docs[docID]
	return d.DocJSON, found
}

func (p *Plugin) allow(r *http.Request, capability string) bool {
	return p.devGrantAll || pluginhost.Allow(r.Context(), p.capabilities, capability)
}

func (p *Plugin) memSave(_ context.Context, req SaveRequest) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	prev, ok := p.docs[req.DocID]
	if ok && req.Rev != 0 && prev.Rev != 0 && req.Rev != prev.Rev {
		return ErrConflict
	}
	next := req.Rev
	if next == 0 {
		next = prev.Rev + 1
	}
	p.docs[req.DocID] = savedDoc{DocJSON: req.DocJSON, Rev: next}
	return nil
}

func (p *Plugin) defaultSource(_ context.Context, _ string) ([]byte, error) {
	return SampleDocument(), nil
}

// SampleDocument returns a copy of the embedded two-page sample PDF.
func SampleDocument() []byte { return slices.Clone(samplePDFBytes()) }

func (p *Plugin) configScriptBytes() []byte {
	b, err := json.Marshal(frameConfig{
		Mode: p.mode.String(), RedactDPI: p.redactDPI, MaxBytes: p.maxBytes, ExportEnabled: p.exportHandler != nil,
	})
	if err != nil {
		panic("pdf: marshal frame config: " + err.Error())
	}
	return []byte("window.__gofastrPdfConfig = " + string(b) + ";\n")
}

func UIHostOption() uihost.Option {
	return uihost.WithExtraScripts(pluginhost.BrokerScriptURL, ConfigScriptURL, AdapterScriptURL)
}

type MountConfig struct {
	DocID, MinHeight, Doc string
}

func Mount(cfg MountConfig) render.HTML {
	if cfg.DocID == "" {
		cfg.DocID = defaultDocID
	}
	if cfg.MinHeight == "" {
		cfg.MinHeight = defaultMinHeight
	}
	return pluginhost.MountMarker(pluginhost.MountConfig{
		Plugin: Name, DocID: cfg.DocID, MinHeight: cfg.MinHeight, Doc: cfg.Doc,
	})
}

func decodeOverlay(raw json.RawMessage) (Overlay, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return Overlay{}, nil
	}
	var o Overlay
	return o, json.Unmarshal(raw, &o)
}
