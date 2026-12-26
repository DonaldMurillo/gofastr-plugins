// Package scanner is the GoFastr barcode-scanner plugin: @zxing/library
// inside an opaque-origin sandboxed iframe fed grayscale pixels by the host.
package scanner

import (
	"encoding/json"
	"net/http"
	"slices"
	"sort"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
)

const (
	Name             = "scanner"
	Version          = "0.1.0"
	RoutePrefix      = "/__gofastr/plugin/scanner"
	FrameHTMLURL     = RoutePrefix + "/scan.html"
	ScanJSURL        = RoutePrefix + "/scan.js"
	ScanCSSURL       = RoutePrefix + "/scan.css"
	AdapterScriptURL = RoutePrefix + "/adapter.js"
	ConfigScriptURL  = RoutePrefix + "/config.js"
	DemoURL          = "/scanner"
	SchemaVersion    = "scanner-v1"
	CapScanDecode    = "scan:decode"

	defaultDocID     = "demo"
	defaultMinHeight = "460px"
	defaultScanRate  = 8
	minScanRate      = 1
	maxScanRate      = 30
)

var knownFormats = map[string]bool{
	"AZTEC": true, "CODABAR": true, "CODE_39": true, "CODE_93": true, "CODE_128": true,
	"DATA_MATRIX": true, "EAN_8": true, "EAN_13": true, "ITF": true, "PDF_417": true,
	"QR_CODE": true, "UPC_A": true, "UPC_E": true,
}

func SupportedFormats() []string {
	out := make([]string, 0, len(knownFormats))
	for name := range knownFormats {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func DefaultFormats() []string      { return SupportedFormats() }
func DefaultCapabilities() []string { return []string{CapScanDecode, "theme:read"} }

type frameConfig struct {
	Formats    []string `json:"formats"`
	ScanRateHz int      `json:"scanRateHz"`
}

// Plugin implements [framework.Plugin] for the sandboxed barcode scanner.
type Plugin struct {
	manifest     pluginhost.Manifest
	capabilities []string
	formats      []string
	scanRateHz   int
	devGrantAll  bool
	withDemoPage bool
	demoRoute    string
}

type Option func(*Plugin)

func WithCapabilities(caps ...string) Option {
	return func(p *Plugin) { p.capabilities = append([]string{}, caps...) }
}
func WithFormats(formats ...string) Option {
	return func(p *Plugin) { p.formats = append([]string{}, formats...) }
}
func WithScanRate(hz int) Option       { return func(p *Plugin) { p.scanRateHz = hz } }
func WithDevGrantAll() Option          { return func(p *Plugin) { p.devGrantAll = true } }
func WithDemoPage() Option             { return func(p *Plugin) { p.withDemoPage = true } }
func WithDemoRoute(path string) Option { return func(p *Plugin) { p.demoRoute = path } }

// New constructs and validates a [Plugin].
func New(opts ...Option) *Plugin {
	p := &Plugin{
		capabilities: DefaultCapabilities(),
		formats:      DefaultFormats(),
		scanRateHz:   defaultScanRate,
		manifest: pluginhost.Manifest{
			Entry:            FrameHTMLURL,
			Isolation:        pluginhost.IsolationSandboxOpaque,
			Sandbox:          []string{pluginhost.DefaultSandbox},
			MinHeight:        defaultMinHeight,
			Schema:           SchemaVersion,
			Title:            "Barcode scanner",
			HostRequirements: []string{pluginhost.HostRequirementPrefix + "camera"},
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	p.validateConfig()
	if len(p.capabilities) == 0 {
		p.capabilities = DefaultCapabilities()
	}
	p.manifest.Capabilities = p.capabilities
	if err := p.manifest.Validate(); err != nil {
		panic("scanner: invalid manifest: " + err.Error())
	}
	return p
}

func (p *Plugin) validateConfig() {
	switch {
	case p.scanRateHz == 0:
		p.scanRateHz = defaultScanRate
	case p.scanRateHz < minScanRate || p.scanRateHz > maxScanRate:
		panic("scanner: scan rate out of range (WithScanRate wants 1..30 Hz)")
	}
	if len(p.formats) == 0 {
		p.formats = DefaultFormats()
	}
	sort.Strings(p.formats)
	p.formats = slices.Compact(p.formats)
	for _, f := range p.formats {
		if !knownFormats[f] {
			panic("scanner: unknown barcode format " + f + " (see scanner.SupportedFormats)")
		}
	}
}

func (p *Plugin) Name() string                  { return Name }
func (p *Plugin) Manifest() pluginhost.Manifest { return p.manifest }
func (p *Plugin) Formats() []string             { return append([]string{}, p.formats...) }
func (p *Plugin) ScanRateHz() int               { return p.scanRateHz }
func (p *Plugin) Capabilities() []string        { return append([]string{}, p.capabilities...) }

// Init registers all asset routes on the app router.
func (p *Plugin) Init(app *framework.App) error {
	rt := app.Router()
	pluginhost.RegisterBrokerRoute(rt)

	srv := pluginhost.NewAssetServer(framedAssets(), RoutePrefix, []pluginhost.AssetSpec{
		{Name: "scan.html", ContentType: "text/html; charset=utf-8", Framed: true},
		{Name: "scan.js", ContentType: "text/javascript; charset=utf-8", Framed: true},
		{Name: "scan.css", ContentType: "text/css; charset=utf-8", Framed: true},
	})
	srv.AddBytes(AdapterScriptURL, "text/javascript; charset=utf-8", false, adapterJSBytes)
	srv.AddBytes(ConfigScriptURL, "text/javascript; charset=utf-8", false, p.configScriptBytes())
	srv.Register(rt)

	if p.withDemoPage {
		demoRoute := p.demoRoute
		if demoRoute == "" {
			demoRoute = DemoURL
		}
		rt.Get(demoRoute, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Security-Policy",
				"default-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; frame-src 'self'; frame-ancestors 'self'; base-uri 'self'")
			render.RespondHTML(w, p.renderDemo(r))
		}))
	}
	return nil
}

func (p *Plugin) allow(r *http.Request, capability string) bool {
	return p.devGrantAll || pluginhost.Allow(r.Context(), p.capabilities, capability)
}

func (p *Plugin) configScriptBytes() []byte {
	b, err := json.Marshal(frameConfig{Formats: p.formats, ScanRateHz: p.scanRateHz})
	if err != nil {
		panic("scanner: marshal frame config: " + err.Error())
	}
	return []byte("window.__gofastrScannerConfig = " + string(b) + ";\n")
}

func UIHostOption() uihost.Option {
	return uihost.WithExtraScripts(pluginhost.BrokerScriptURL, ConfigScriptURL, AdapterScriptURL)
}

type MountConfig struct {
	DocID        string
	MinHeight    string
	Capabilities string
}

// Mount renders the scanner plugin mount marker.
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
