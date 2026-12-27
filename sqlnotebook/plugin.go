// Package sqlnotebook runs sql.js (SQLite compiled to WebAssembly) inside an
// opaque-origin sandboxed iframe with narrow 'wasm-unsafe-eval' CSP.
package sqlnotebook

import (
	"encoding/json"
	"strings"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
)

const (
	Name             = "sqlnotebook"
	Version          = "0.1.0"
	SchemaVersion    = "sqlnotebook.v1"
	RoutePrefix      = "/__gofastr/plugin/sqlnotebook"
	FrameHTMLURL     = RoutePrefix + "/frame.html"
	NotebookJSURL    = RoutePrefix + "/notebook.js"
	SqlWasmJSURL     = RoutePrefix + "/sql-wasm.js"
	SqlWasmWasmURL   = RoutePrefix + "/sql-wasm.wasm"
	AdapterScriptURL = RoutePrefix + "/adapter.js"
	DemoURL          = "/sqlnotebook"

	defaultDocID     = "demo"
	defaultMinHeight = "360px"
)

func DefaultCapabilities() []string { return []string{"theme:read"} }

const DefaultSeed = `CREATE TABLE plugins (
  name      TEXT PRIMARY KEY,
  isolation TEXT NOT NULL
);
INSERT INTO plugins (name, isolation) VALUES
  ('richtext', 'sandbox-iframe-opaque'),
  ('mermaid', 'sandbox-iframe-opaque'),
  ('monaco', 'sandbox-iframe-opaque'),
  ('pdf', 'sandbox-iframe-opaque'),
  ('datagrid', 'sandbox-iframe-opaque'),
  ('chart', 'sandbox-iframe-opaque'),
  ('calendar', 'sandbox-iframe-opaque'),
  ('whiteboard', 'sandbox-iframe-opaque'),
  ('scanner', 'sandbox-iframe-opaque'),
  ('genui', 'sandbox-iframe-opaque'),
  ('tour', 'trusted-host-page'),
  ('map', 'trusted-host-page');`

// Plugin implements [framework.Plugin] for the sandboxed SQL notebook.
type Plugin struct {
	manifest     pluginhost.Manifest
	capabilities []string
	seed         string
	devGrantAll  bool
	withDemoPage bool
}

type Option func(*Plugin)

func WithSeed(sql string) Option { return func(p *Plugin) { p.seed = sql } }
func WithDevGrantAll() Option    { return func(p *Plugin) { p.devGrantAll = true } }
func WithDemoPage() Option       { return func(p *Plugin) { p.withDemoPage = true } }

func New(opts ...Option) *Plugin {
	p := &Plugin{
		capabilities: DefaultCapabilities(),
		seed:         DefaultSeed,
		manifest: pluginhost.Manifest{
			Entry:        FrameHTMLURL,
			Isolation:    pluginhost.IsolationSandboxOpaque,
			Sandbox:      []string{pluginhost.DefaultSandbox},
			CSP:          []string{"'wasm-unsafe-eval'"},
			Capabilities: DefaultCapabilities(),
			MinHeight:    defaultMinHeight,
			Schema:       SchemaVersion,
			Title:        "SQL notebook",
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	if strings.TrimSpace(p.seed) == "" {
		panic("sqlnotebook: WithSeed requires non-empty SQL (seed a comment if the engine must start empty)")
	}
	p.manifest.Capabilities = p.capabilities
	if err := p.manifest.Validate(); err != nil {
		panic("sqlnotebook: invalid manifest: " + err.Error())
	}
	return p
}

func (p *Plugin) Name() string                  { return Name }
func (p *Plugin) Manifest() pluginhost.Manifest { return p.manifest }
func (p *Plugin) Seed() string                  { return p.seed }
func (p *Plugin) Capabilities() []string        { return append([]string{}, p.capabilities...) }

func UIHostOption() uihost.Option {
	return uihost.WithExtraScripts(pluginhost.BrokerScriptURL, AdapterScriptURL)
}

type MountConfig struct {
	DocID     string
	Seed      string
	MinHeight string
}

func Mount(cfg MountConfig) render.HTML {
	if cfg.DocID == "" {
		cfg.DocID = defaultDocID
	}
	if cfg.MinHeight == "" {
		cfg.MinHeight = defaultMinHeight
	}
	doc := ""
	if strings.TrimSpace(cfg.Seed) != "" {
		b, err := json.Marshal(cfg.Seed)
		if err != nil {
			panic("sqlnotebook: marshal seed doc: " + err.Error())
		}
		doc = string(b)
	}
	return pluginhost.MountMarker(pluginhost.MountConfig{
		Plugin:    Name,
		DocID:     cfg.DocID,
		MinHeight: cfg.MinHeight,
		Doc:       doc,
	})
}
