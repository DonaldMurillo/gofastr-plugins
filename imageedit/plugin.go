// Package imageedit is the GoFastr image crop / annotate / redact plugin.
// Bytes cross the postMessage bridge (connect-src 'none' in the frame);
// the canonical doc (imageedit-v1) is an operation list re-rendered server-side
// in fixed order: crop → rotate → annotate → redact.
package imageedit

import (
	"context"
	"encoding/base64"
	"net/http"
	"slices"
	"sync"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/access"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
)

const (
	Name             = "imageedit"
	Version          = "0.1.0"
	RoutePrefix      = "/__gofastr/plugin/imageedit"
	EditorHTMLURL    = RoutePrefix + "/editor.html"
	EditorJSURL      = RoutePrefix + "/editor.js"
	EditorCSSURL     = RoutePrefix + "/editor.css"
	AdapterScriptURL = RoutePrefix + "/adapter.js"
	ConfigScriptURL  = RoutePrefix + "/config.js"
	ImageRoute       = RoutePrefix + "/img/{id}"
	UploadURL        = RoutePrefix + "/upload"
	SaveURL          = RoutePrefix + "/save"
	ExportURL        = RoutePrefix + "/export"
	DemoURL          = "/imageedit"
	SchemaVersion    = "imageedit-v1"
	CapUploadImages  = "upload:images"

	defaultDocID       = "demo"
	defaultDocField    = "imageedit_doc"
	defaultMinHeight   = "520px"
	defaultMaxBytes    = int64(16 << 20)
	defaultMaxPixels   = 24_000_000
	defaultMaxDim      = 8192
	defaultJPEGQuality = 90
)

// DefaultCapabilities is the always-on grant set advertised to the frame.
func DefaultCapabilities() []string {
	return []string{"document:read", "document:write", "theme:read"}
}

// Rect is an axis-aligned integer rectangle in source-image pixels.
type Rect struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

// SrcRef identifies the image an operation list applies to.
type SrcRef struct {
	Kind   string `json:"kind"`
	Ref    string `json:"ref"`
	SHA256 string `json:"sha256,omitempty"`
}

// Annotation is one non-destructive marking drawn above the image.
type Annotation struct {
	ID    string `json:"id"`
	Type  string `json:"type"`
	Color string `json:"color"`
	Width int    `json:"width"`
	X     int    `json:"x"`
	Y     int    `json:"y"`
	W     int    `json:"w"`
	H     int    `json:"h"`
	X2    int    `json:"x2"`
	Y2    int    `json:"y2"`
	Size  int    `json:"size"`
	Text  string `json:"text"`
}

// Redaction is one destructive filled region applied last in the pipeline.
type Redaction struct {
	ID   string `json:"id"`
	Rect Rect   `json:"rect"`
	Fill string `json:"fill"`
}

// Doc is the canonical imageedit-v1 operation list.
type Doc struct {
	SchemaVersion string       `json:"schemaVersion"`
	Src           SrcRef       `json:"src"`
	Crop          *Rect        `json:"crop,omitempty"`
	Rotate        int          `json:"rotate"`
	Annotations   []Annotation `json:"annotations"`
	Redactions    []Redaction  `json:"redactions"`
	Rev           int          `json:"rev"`
}

// UploadRequest carries raw uploaded image bytes and header dimensions.
type UploadRequest struct {
	Bytes  []byte
	Format string // "png" | "jpeg"
	Width  int
	Height int
}

// ExportRequest carries the server-rendered export bytes and verification report.
type ExportRequest struct {
	DocID  string
	Doc    Doc
	Bytes  []byte
	Format string // "png" | "jpeg"
	Width  int
	Height int
	SHA256 string
	Report VerifyReport
}

// SaveRequest is the operation-list persist signal (POST /save).
type SaveRequest struct {
	DocID         string
	Doc           Doc
	DocJSON       string
	SchemaVersion string
	Rev           int
}

// Plugin is the image editor implementing [framework.Plugin].
type Plugin struct {
	manifest      pluginhost.Manifest
	capabilities  []string
	maxBytes      int64
	maxPixels     int
	maxDim        int
	jpegQuality   int
	devGrantAll   bool
	withDemoPage  bool
	demoRoute     string
	source        func(ctx context.Context, id string) ([]byte, error)
	uploadHandler func(ctx context.Context, req UploadRequest) (string, error)
	saveHandler   func(ctx context.Context, req SaveRequest) error
	exportHandler func(ctx context.Context, req ExportRequest) (string, error)

	mu   sync.Mutex
	docs map[string]string
}

// Option configures a [Plugin].
type Option func(*Plugin)

func WithSource(fn func(ctx context.Context, id string) ([]byte, error)) Option {
	return func(p *Plugin) { p.source = fn }
}
func WithUploadHandler(fn func(ctx context.Context, req UploadRequest) (string, error)) Option {
	return func(p *Plugin) { p.uploadHandler = fn }
}
func WithSaveHandler(fn func(ctx context.Context, req SaveRequest) error) Option {
	return func(p *Plugin) { p.saveHandler = fn }
}
func WithExportHandler(fn func(ctx context.Context, req ExportRequest) (string, error)) Option {
	return func(p *Plugin) { p.exportHandler = fn }
}
func WithMaxBytes(n int64) Option  { return func(p *Plugin) { p.maxBytes = n } }
func WithMaxPixels(n int) Option   { return func(p *Plugin) { p.maxPixels = n } }
func WithMaxDim(n int) Option      { return func(p *Plugin) { p.maxDim = n } }
func WithJPEGQuality(q int) Option { return func(p *Plugin) { p.jpegQuality = q } }
func WithDevGrantAll() Option      { return func(p *Plugin) { p.devGrantAll = true } }
func WithCapabilities(c ...string) Option {
	return func(p *Plugin) { p.capabilities = slices.Clone(c) }
}
func WithDemoPage() Option             { return func(p *Plugin) { p.withDemoPage = true } }
func WithDemoRoute(path string) Option { return func(p *Plugin) { p.demoRoute = path } }

// New constructs and validates a Plugin.
func New(opts ...Option) *Plugin {
	p := &Plugin{
		capabilities: DefaultCapabilities(),
		maxBytes:     defaultMaxBytes,
		maxPixels:    defaultMaxPixels,
		maxDim:       defaultMaxDim,
		jpegQuality:  defaultJPEGQuality,
		docs:         make(map[string]string),
		manifest: pluginhost.Manifest{
			Entry:        EditorHTMLURL,
			Isolation:    pluginhost.IsolationSandboxOpaque,
			Sandbox:      []string{pluginhost.DefaultSandbox},
			Capabilities: DefaultCapabilities(),
			MinHeight:    defaultMinHeight,
			Schema:       SchemaVersion,
			Title:        "Image editor",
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
	if p.exportHandler == nil {
		p.exportHandler = p.dataURLExport
	}
	if p.uploadHandler != nil && !slices.Contains(p.capabilities, CapUploadImages) {
		p.capabilities = append(p.capabilities, CapUploadImages)
	}
	p.validateConfig()
	p.manifest.Capabilities = p.capabilities
	if err := p.manifest.Validate(); err != nil {
		panic("imageedit: invalid manifest: " + err.Error())
	}
	return p
}

func (p *Plugin) validateConfig() {
	switch {
	case p.maxBytes <= 0:
		panic("imageedit: WithMaxBytes must be positive")
	case p.maxPixels <= 0:
		panic("imageedit: WithMaxPixels must be positive")
	case p.maxDim <= 0:
		panic("imageedit: WithMaxDim must be positive")
	case p.jpegQuality < 1 || p.jpegQuality > 95:
		panic("imageedit: WithJPEGQuality out of range (1..95)")
	case p.grantsCapability(CapUploadImages) && p.uploadHandler == nil:
		panic("imageedit: upload:images granted but no upload handler " +
			"(a wildcard grant like *:* implies it) — supply WithUploadHandler " +
			"or drop the capability from WithCapabilities")
	}
}

func (p *Plugin) grantsCapability(capability string) bool {
	granted := make([]access.Permission, len(p.capabilities))
	for i, c := range p.capabilities {
		granted[i] = access.Permission(c)
	}
	return access.ScopeMatch(granted, access.Permission(capability))
}

func (p *Plugin) Name() string                  { return Name }
func (p *Plugin) Manifest() pluginhost.Manifest { return p.manifest }
func (p *Plugin) Capabilities() []string        { return slices.Clone(p.capabilities) }

// Init registers asset and RPC routes on the app's router.
func (p *Plugin) Init(app *framework.App) error {
	rt := app.Router()
	pluginhost.RegisterBrokerRoute(rt)

	srv := pluginhost.NewAssetServer(framedAssets(), RoutePrefix, []pluginhost.AssetSpec{
		{Name: "editor.html", ContentType: "text/html; charset=utf-8", Framed: true},
		{Name: "editor.js", ContentType: "text/javascript; charset=utf-8", Framed: true},
		{Name: "editor.css", ContentType: "text/css; charset=utf-8", Framed: true},
	})
	srv.AddBytes(AdapterScriptURL, "text/javascript; charset=utf-8", false, adapterJSBytes)
	srv.AddBytes(ConfigScriptURL, "text/javascript; charset=utf-8", false, p.configScriptBytes())
	srv.Register(rt)

	rt.Get(ImageRoute, http.HandlerFunc(p.handleImage))
	rt.Post(UploadURL, http.HandlerFunc(p.handleUpload))
	rt.Post(SaveURL, http.HandlerFunc(p.handleSave))
	rt.Post(ExportURL, http.HandlerFunc(p.handleExport))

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

// LoadDoc returns the last-saved operation-list JSON for docID.
func (p *Plugin) LoadDoc(_ context.Context, docID string) (string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	d, found := p.docs[docID]
	return d, found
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

func (p *Plugin) defaultSource(_ context.Context, _ string) ([]byte, error) {
	return SampleImage(), nil
}

func (p *Plugin) dataURLExport(_ context.Context, req ExportRequest) (string, error) {
	mime := "image/png"
	if req.Format == "jpeg" {
		mime = "image/jpeg"
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(req.Bytes), nil
}

func (p *Plugin) configScriptBytes() []byte {
	upload := "false"
	if p.grantsCapability(CapUploadImages) {
		upload = "true"
	}
	return []byte("window.__gofastrImageeditConfig={\"uploadEnabled\":" + upload + "}\n")
}

// UIHostOption injects broker, config, and adapter scripts in required order.
func UIHostOption() uihost.Option {
	return uihost.WithExtraScripts(pluginhost.BrokerScriptURL, ConfigScriptURL, AdapterScriptURL)
}

// MountConfig configures [Mount].
type MountConfig struct {
	DocID, Doc, Field, MinHeight, Capabilities string
}

// Mount renders the mount marker plus hidden input synced on docChanged.
func Mount(cfg MountConfig) render.HTML {
	if cfg.DocID == "" {
		cfg.DocID = defaultDocID
	}
	if cfg.Field == "" {
		cfg.Field = defaultDocField
	}
	if cfg.MinHeight == "" {
		cfg.MinHeight = defaultMinHeight
	}
	return pluginhost.MountMarker(pluginhost.MountConfig{
		Plugin:       Name,
		DocID:        cfg.DocID,
		MinHeight:    cfg.MinHeight,
		Doc:          cfg.Doc,
		Capabilities: cfg.Capabilities,
		Attributes:   []pluginhost.Attribute{{Name: "data-fui-plugin-field", Value: cfg.Field}},
		Fields:       []pluginhost.Field{{Name: cfg.Field}},
	})
}
