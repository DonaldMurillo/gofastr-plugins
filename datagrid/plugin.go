// Package datagrid is the GoFastr data-grid plugin: AG Grid Community inside an
// opaque-origin sandboxed iframe, with sort, filter, paging, cell writes, and CSV
// export executed host-side.
package datagrid

import (
	"context"
	"fmt"
	"io"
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
	Name             = "datagrid"
	Version          = "0.1.0"
	RoutePrefix      = "/__gofastr/plugin/datagrid"
	GridHTMLURL      = RoutePrefix + "/grid.html"
	GridJSURL        = RoutePrefix + "/grid.js"
	GridCSSURL       = RoutePrefix + "/grid.css"
	AdapterScriptURL = RoutePrefix + "/adapter.js"
	ConfigScriptURL  = RoutePrefix + "/config.js"
	RowsURL          = RoutePrefix + "/rows"
	CellWriteURL     = RoutePrefix + "/cell"
	ExportURL        = RoutePrefix + "/export"
	SaveURL          = RoutePrefix + "/save"
	DemoURL          = "/datagrid"
	SchemaVersion    = "datagrid-v1"

	CapDataWrite  = "data:write"
	CapDataExport = "data:export"

	defaultDocID     = "demo"
	defaultDocField  = "datagrid_doc"
	defaultMinHeight = "560px"
	defaultPageSize  = 100
)

// DefaultCapabilities returns the always-on grant set (data:read, theme:read).
func DefaultCapabilities() []string { return []string{"data:read", "theme:read"} }

type Column struct {
	Field      string `json:"field"`
	Header     string `json:"header"`
	Width      int    `json:"width,omitempty"`
	Type       string `json:"type,omitempty"`
	Sortable   bool   `json:"sortable,omitempty"`
	Filterable bool   `json:"filterable,omitempty"`
	Editable   bool   `json:"editable,omitempty"`
}

type SortModel struct {
	Field string `json:"field"`
	Dir   string `json:"dir"`
}

type Doc struct {
	SchemaVersion string      `json:"schemaVersion"`
	Columns       []Column    `json:"columns"`
	Sort          []SortModel `json:"sort,omitempty"`
	Filter        string      `json:"filter,omitempty"`
	PageSize      int         `json:"pageSize,omitempty"`
}

type RowsQuery struct {
	DocID    string
	StartRow int
	EndRow   int
	Sort     []SortModel
	Filter   string
	Columns  []Column
}

type Row struct {
	ID    string            `json:"id"`
	Cells map[string]string `json:"cells"`
}

type RowsPage struct {
	Rows    []Row `json:"rows"`
	LastRow int   `json:"lastRow"`
}

type CellWriteRequest struct {
	DocID, RowID, Field, Value string
}

type ExportRequest struct {
	DocID    string
	Format   string
	Columns  []Column
	Sort     []SortModel
	Filter   string
	CSV      io.Reader
	RowCount int
}

type SaveRequest struct {
	DocID         string
	Doc           Doc
	DocJSON       string
	SchemaVersion string
}

// Plugin implements [framework.Plugin] for the GoFastr data grid.
type Plugin struct {
	capabilities   []string
	manifest       pluginhost.Manifest
	devGrantAll    bool
	withDemoPage   bool
	demoRoute      string
	demoDoc        *Doc
	rowsSource     func(ctx context.Context, q RowsQuery) (RowsPage, error)
	cellWriteHandl func(ctx context.Context, req CellWriteRequest) error
	exportHandler  func(ctx context.Context, req ExportRequest) (string, error)
	saveHandler    func(ctx context.Context, req SaveRequest) error

	mu   sync.RWMutex
	docs map[string]string
}

// Option configures a [Plugin].
type Option func(*Plugin)

func WithRowsSource(fn func(ctx context.Context, q RowsQuery) (RowsPage, error)) Option {
	return func(p *Plugin) { p.rowsSource = fn }
}
func WithCellWriteHandler(fn func(ctx context.Context, req CellWriteRequest) error) Option {
	return func(p *Plugin) { p.cellWriteHandl = fn }
}
func WithExportHandler(fn func(ctx context.Context, req ExportRequest) (string, error)) Option {
	return func(p *Plugin) { p.exportHandler = fn }
}
func WithSaveHandler(fn func(ctx context.Context, req SaveRequest) error) Option {
	return func(p *Plugin) { p.saveHandler = fn }
}
func WithDemoDoc(doc Doc) Option       { return func(p *Plugin) { d := doc; p.demoDoc = &d } }
func WithDevGrantAll() Option          { return func(p *Plugin) { p.devGrantAll = true } }
func WithDemoPage() Option             { return func(p *Plugin) { p.withDemoPage = true } }
func WithDemoRoute(path string) Option { return func(p *Plugin) { p.demoRoute = path } }
func WithCapabilities(caps ...string) Option {
	return func(p *Plugin) { p.capabilities = append([]string{}, caps...) }
}

func New(opts ...Option) *Plugin {
	p := &Plugin{
		capabilities: DefaultCapabilities(),
		docs:         make(map[string]string),
		manifest: pluginhost.Manifest{
			Entry:        GridHTMLURL,
			Isolation:    pluginhost.IsolationSandboxOpaque,
			Sandbox:      []string{pluginhost.DefaultSandbox},
			Capabilities: DefaultCapabilities(),
			MinHeight:    defaultMinHeight,
			Schema:       SchemaVersion,
			Title:        "Data grid",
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
	if p.cellWriteHandl != nil && !slices.Contains(p.capabilities, CapDataWrite) {
		p.capabilities = append(p.capabilities, CapDataWrite)
	}
	if p.exportHandler != nil && !slices.Contains(p.capabilities, CapDataExport) {
		p.capabilities = append(p.capabilities, CapDataExport)
	}
	if p.rowsSource == nil {
		panic("datagrid: no rows source configured — supply WithRowsSource")
	}
	if p.grantsCapability(CapDataWrite) && p.cellWriteHandl == nil {
		panic("datagrid: data:write granted but no cell write handler — supply WithCellWriteHandler or drop the capability from WithCapabilities")
	}
	if p.grantsCapability(CapDataExport) && p.exportHandler == nil {
		panic("datagrid: data:export granted but no export handler — supply WithExportHandler or drop the capability from WithCapabilities")
	}
	p.manifest.Capabilities = p.capabilities
	if err := p.manifest.Validate(); err != nil {
		panic("datagrid: invalid manifest: " + err.Error())
	}
	return p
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
func (p *Plugin) Capabilities() []string        { return append([]string{}, p.capabilities...) }

func (p *Plugin) Init(app *framework.App) error {
	rt := app.Router()
	pluginhost.RegisterBrokerRoute(rt)

	srv := pluginhost.NewAssetServer(framedAssets(), RoutePrefix, []pluginhost.AssetSpec{
		{Name: "grid.html", ContentType: "text/html; charset=utf-8", Framed: true},
		{Name: "grid.js", ContentType: "text/javascript; charset=utf-8", Framed: true},
		{Name: "grid.css", ContentType: "text/css; charset=utf-8", Framed: true},
	})
	srv.AddBytes(AdapterScriptURL, "text/javascript; charset=utf-8", false, adapterJSBytes)
	srv.AddBytes(ConfigScriptURL, "text/javascript; charset=utf-8", false, p.configScriptBytes())
	srv.Register(rt)

	rt.Post(RowsURL, http.HandlerFunc(p.handleRows))
	rt.Post(CellWriteURL, http.HandlerFunc(p.handleCellWrite))
	rt.Post(ExportURL, http.HandlerFunc(p.handleExport))
	rt.Post(SaveURL, http.HandlerFunc(p.handleSave))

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

func (p *Plugin) configScriptBytes() []byte {
	return fmt.Appendf(nil, "window.__gofastrDatagridConfig={\"writeEnabled\":%t,\"exportEnabled\":%t}\n",
		p.grantsCapability(CapDataWrite), p.grantsCapability(CapDataExport))
}

func UIHostOption() uihost.Option {
	return uihost.WithExtraScripts(pluginhost.BrokerScriptURL, ConfigScriptURL, AdapterScriptURL)
}

type MountConfig struct {
	DocID, Doc, Field, MinHeight, Capabilities string
}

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
