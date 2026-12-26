package monaco

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
)

const (
	Name             = "monaco"
	Version          = "0.1.0-phase0"
	RoutePrefix      = "/__gofastr/plugin/monaco"
	EditorHTMLURL    = RoutePrefix + "/editor.html"
	EditorJSURL      = RoutePrefix + "/editor.js"
	EditorCSSURL     = RoutePrefix + "/editor.css"
	AdapterScriptURL = RoutePrefix + "/adapter.js"
	ConfigScriptURL  = RoutePrefix + "/config.js"
	SaveURL          = RoutePrefix + "/save"
	DemoURL          = "/monaco"
	SchemaVersion    = "monaco-v1"

	defaultDocID         = "demo"
	defaultCodeField     = "code"
	defaultLanguageField = "language"
	defaultMinHeight     = "320px"
)

func DefaultCapabilities() []string { return []string{"document:read", "document:write", "theme:read"} }

type savedDoc struct {
	Code     string `json:"code"`
	Language string `json:"language"`
}

// Plugin implements [framework.Plugin] for the sandboxed Monaco code editor.
type Plugin struct {
	devGrantAll   bool
	withDemoPage  bool
	capabilities  []string
	defaultConfig EditorConfig
	saveHandler   func(ctx context.Context, req SaveRequest) error
	manifest      pluginhost.Manifest
	mu            sync.RWMutex
	docs          map[string]savedDoc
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
func WithLanguage(lang string) Option {
	return func(p *Plugin) {
		if lang != "" {
			p.defaultConfig.Language = lang
		}
	}
}
func WithTheme(theme string) Option {
	return func(p *Plugin) {
		if theme != "" {
			p.defaultConfig.Theme = theme
		}
	}
}
func WithReadOnly() Option                   { return func(p *Plugin) { p.defaultConfig.ReadOnly = true } }
func WithMinimap() Option                    { return func(p *Plugin) { p.defaultConfig.Minimap = true } }
func WithWordWrap() Option                   { return func(p *Plugin) { p.defaultConfig.WordWrap = true } }
func WithoutLineNumbers() Option             { return func(p *Plugin) { p.defaultConfig.LineNumbers = false } }
func WithWorkers() Option                    { return func(p *Plugin) { p.defaultConfig.Workers = true } }
func WithEditorConfig(c EditorConfig) Option { return func(p *Plugin) { p.defaultConfig = c } }

func WithFontSize(px int) Option {
	return func(p *Plugin) {
		if px > 0 {
			p.defaultConfig.FontSize = px
		}
	}
}

func WithDiff(original, modified, language string) Option {
	return func(p *Plugin) {
		p.defaultConfig.Diff = &DiffConfig{Original: original, Modified: modified, Language: language}
	}
}

// New constructs and validates a [Plugin].
func New(opts ...Option) *Plugin {
	p := &Plugin{
		capabilities:  DefaultCapabilities(),
		docs:          map[string]savedDoc{},
		defaultConfig: EditorConfig{Language: "plaintext", Theme: "auto", LineNumbers: true, FontSize: 14},
		manifest: pluginhost.Manifest{
			Entry:        EditorHTMLURL,
			Isolation:    pluginhost.IsolationSandboxOpaque,
			Sandbox:      []string{pluginhost.DefaultSandbox},
			Capabilities: DefaultCapabilities(),
			MinHeight:    defaultMinHeight,
			Schema:       SchemaVersion,
			Title:        "Monaco code editor",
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
		panic("monaco: invalid manifest: " + err.Error())
	}
	return p
}

func (p *Plugin) Name() string                  { return Name }
func (p *Plugin) Manifest() pluginhost.Manifest { return p.manifest }
func (p *Plugin) DefaultConfig() EditorConfig   { return p.defaultConfig }
func (p *Plugin) Capabilities() []string        { return append([]string{}, p.capabilities...) }

// Init registers all asset and RPC routes on the app router.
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

func (p *Plugin) configScriptBytes() []byte {
	b, err := json.Marshal(p.defaultConfig)
	if err != nil {
		panic("monaco: marshal default config: " + err.Error())
	}
	return []byte("window.__gofastrMonacoConfig = " + string(b) + ";\n")
}

// LoadDoc returns the last-saved canonical {code, language} JSON for docID.
func (p *Plugin) LoadDoc(_ context.Context, docID string) (string, bool) {
	p.mu.RLock()
	d, found := p.docs[docID]
	p.mu.RUnlock()
	if !found {
		return "", false
	}
	b, _ := json.Marshal(d)
	return string(b), true
}

func (p *Plugin) allow(r *http.Request, cap string) bool {
	return p.devGrantAll || pluginhost.Allow(r.Context(), p.capabilities, cap)
}

func (p *Plugin) memSave(_ context.Context, req SaveRequest) error {
	p.mu.Lock()
	p.docs[req.DocID] = savedDoc{Code: req.Code, Language: req.Language}
	p.mu.Unlock()
	return nil
}

func UIHostOption() uihost.Option {
	return uihost.WithExtraScripts(pluginhost.BrokerScriptURL, ConfigScriptURL, AdapterScriptURL)
}

type MountConfig struct {
	DocID         string
	CodeField     string
	LanguageField string
	MinHeight     string
	Doc           string
}

// Mount renders the Monaco mount marker and synced hidden inputs.
func Mount(cfg MountConfig) render.HTML {
	if cfg.DocID == "" {
		cfg.DocID = defaultDocID
	}
	if cfg.CodeField == "" {
		cfg.CodeField = defaultCodeField
	}
	if cfg.LanguageField == "" {
		cfg.LanguageField = defaultLanguageField
	}
	if cfg.MinHeight == "" {
		cfg.MinHeight = defaultMinHeight
	}
	return pluginhost.MountMarker(pluginhost.MountConfig{
		Plugin:     Name,
		DocID:      cfg.DocID,
		MinHeight:  cfg.MinHeight,
		Doc:        cfg.Doc,
		Attributes: []pluginhost.Attribute{{Name: "data-fui-plugin-for", Value: cfg.CodeField + "," + cfg.LanguageField}},
		Fields:     []pluginhost.Field{{Name: cfg.CodeField}, {Name: cfg.LanguageField}},
	})
}

type EditorConfig struct {
	Language    string      `json:"language"`
	Theme       string      `json:"theme"`
	ReadOnly    bool        `json:"readOnly"`
	Minimap     bool        `json:"minimap"`
	WordWrap    bool        `json:"wordWrap"`
	LineNumbers bool        `json:"lineNumbers"`
	FontSize    int         `json:"fontSize"`
	Workers     bool        `json:"workers"`
	Diff        *DiffConfig `json:"diff,omitempty"`
}

type DiffConfig struct {
	Original string `json:"original"`
	Modified string `json:"modified"`
	Language string `json:"language,omitempty"`
}

var ErrConflict = errors.New("monaco: save conflict")

type SaveRequest struct {
	DocID         string
	Code          string
	Language      string
	SchemaVersion string
}
