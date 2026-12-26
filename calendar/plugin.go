// Package calendar is the GoFastr calendar plugin: server-owned RRULE expansion,
// IANA timezone resolution, and conflict detection rendered in a sandboxed iframe.
package calendar

import (
	"context"
	"maps"
	"net/http"
	"sync"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/access"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
)

const (
	Name             = "calendar"
	Version          = "0.1.0"
	RoutePrefix      = "/__gofastr/plugin/calendar"
	AppHTMLURL       = RoutePrefix + "/app.html"
	AppJSURL         = RoutePrefix + "/app.js"
	AppCSSURL        = RoutePrefix + "/app.css"
	AdapterScriptURL = RoutePrefix + "/adapter.js"
	OccurrencesURL   = RoutePrefix + "/occurrences"
	MoveURL          = RoutePrefix + "/move"
	SaveURL          = RoutePrefix + "/save"
	DemoURL          = "/calendar"
	SchemaVersion    = "calendar-v1"

	CapDocRead   = "document:read"
	CapDocWrite  = "document:write"
	CapThemeRead = "theme:read"

	defaultDocID     = "demo"
	defaultDocField  = "calendar_doc"
	defaultMinHeight = "620px"
)

// DefaultCapabilities returns the default grant set for the calendar plugin.
func DefaultCapabilities() []string { return []string{CapDocRead, CapDocWrite, CapThemeRead} }

// EventsSource supplies the server-side event definitions.
type EventsSource func(ctx context.Context) ([]Event, error)

// MoveHandler persists a resolved per-instance override.
type MoveHandler func(ctx context.Context, ov Override) error

// SaveHandler persists the view-state document.
type SaveHandler func(ctx context.Context, req SaveRequest) error

// Plugin implements [framework.Plugin] for the GoFastr calendar.
type Plugin struct {
	capabilities []string
	manifest     pluginhost.Manifest
	eventsSource EventsSource
	moveHandler  MoveHandler
	saveHandler  SaveHandler
	demoDoc      *Doc
	withDemoPage bool
	demoRoute    string
	devGrantAll  bool

	mu         sync.RWMutex
	docs       map[string]string
	overrides  map[overrideKey]Override
	eventsOnce sync.Once
	cachedEvts []Event
}

// Option configures a [Plugin].
type Option func(*Plugin)

func WithEventsSource(fn EventsSource) Option { return func(p *Plugin) { p.eventsSource = fn } }
func WithMoveHandler(fn MoveHandler) Option   { return func(p *Plugin) { p.moveHandler = fn } }
func WithSaveHandler(fn SaveHandler) Option   { return func(p *Plugin) { p.saveHandler = fn } }
func WithDemoDoc(doc Doc) Option              { return func(p *Plugin) { d := doc; p.demoDoc = &d } }
func WithDevGrantAll() Option                 { return func(p *Plugin) { p.devGrantAll = true } }
func WithDemoPage() Option                    { return func(p *Plugin) { p.withDemoPage = true } }
func WithDemoRoute(path string) Option        { return func(p *Plugin) { p.demoRoute = path } }
func WithCapabilities(caps ...string) Option {
	return func(p *Plugin) { p.capabilities = append([]string{}, caps...) }
}

func New(opts ...Option) *Plugin {
	p := &Plugin{
		capabilities: DefaultCapabilities(),
		docs:         make(map[string]string),
		overrides:    make(map[overrideKey]Override),
		manifest: pluginhost.Manifest{
			Entry:        AppHTMLURL,
			Isolation:    pluginhost.IsolationSandboxOpaque,
			Sandbox:      []string{pluginhost.DefaultSandbox},
			Capabilities: DefaultCapabilities(),
			MinHeight:    defaultMinHeight,
			Schema:       SchemaVersion,
			Title:        "Calendar",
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
	if p.moveHandler == nil {
		p.moveHandler = p.memMove
	}
	if p.saveHandler == nil {
		p.saveHandler = p.memSave
	}
	if p.eventsSource == nil {
		panic("calendar: no events source configured — supply WithEventsSource (a calendar with no server-side events has nothing for Go to be right about)")
	}
	p.manifest.Capabilities = p.capabilities
	if err := p.manifest.Validate(); err != nil {
		panic("calendar: invalid manifest: " + err.Error())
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

// Init registers every asset and RPC route on the app's router.
func (p *Plugin) Init(app *framework.App) error {
	rt := app.Router()
	pluginhost.RegisterBrokerRoute(rt)

	srv := pluginhost.NewAssetServer(framedAssets(), RoutePrefix, []pluginhost.AssetSpec{
		{Name: "app.html", ContentType: "text/html; charset=utf-8", Framed: true},
		{Name: "app.js", ContentType: "text/javascript; charset=utf-8", Framed: true},
		{Name: "app.css", ContentType: "text/css; charset=utf-8", Framed: true},
	})
	srv.AddBytes(AdapterScriptURL, "text/javascript; charset=utf-8", false, adapterJSBytes)
	srv.Register(rt)

	rt.Post(OccurrencesURL, http.HandlerFunc(p.handleOccurrences))
	rt.Post(MoveURL, http.HandlerFunc(p.handleMove))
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

func (p *Plugin) events(ctx context.Context) ([]Event, error) {
	p.eventsOnce.Do(func() {
		if evts, err := p.eventsSource(ctx); err == nil {
			p.cachedEvts = evts
		}
	})
	if p.cachedEvts != nil {
		return p.cachedEvts, nil
	}
	return p.eventsSource(ctx)
}

func (p *Plugin) currentOverrides() map[overrideKey]Override {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return maps.Clone(p.overrides)
}

func (p *Plugin) memMove(_ context.Context, ov Override) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.overrides[ov.key()] = ov
	return nil
}

func (p *Plugin) memSave(_ context.Context, req SaveRequest) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.docs[req.DocID] = req.DocJSON
	return nil
}

// LoadDoc returns the last-saved view-state JSON for docID.
func (p *Plugin) LoadDoc(_ context.Context, docID string) (string, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	d, ok := p.docs[docID]
	return d, ok
}

// Overrides returns all recorded per-instance edits.
func (p *Plugin) Overrides() []Override {
	p.mu.RLock()
	defer p.mu.RUnlock()
	out := make([]Override, 0, len(p.overrides))
	for _, ov := range p.overrides {
		out = append(out, ov)
	}
	return out
}

func (p *Plugin) allow(r *http.Request, capability string) bool {
	return p.devGrantAll || pluginhost.Allow(r.Context(), p.capabilities, capability)
}

// UIHostOption injects the platform broker and calendar adapter scripts.
func UIHostOption() uihost.Option {
	return uihost.WithExtraScripts(pluginhost.BrokerScriptURL, AdapterScriptURL)
}

// MountConfig configures [Mount].
type MountConfig struct {
	DocID        string
	Doc          string
	Field        string
	MinHeight    string
	Capabilities string
}

// Mount renders the mount marker and hidden input synced on docChanged.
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
