// Package whiteboard is the GoFastr collaborative-whiteboard plugin: an
// opaque-origin sandboxed iframe whose Yjs CRDT updates are relayed by the host.
package whiteboard

import (
	"context"
	"net/http"
	"slices"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/access"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
)

const (
	Name             = "whiteboard"
	Version          = "0.1.0"
	RoutePrefix      = "/__gofastr/plugin/whiteboard"
	BoardHTMLURL     = RoutePrefix + "/board.html"
	BoardJSURL       = RoutePrefix + "/board.js"
	BoardCSSURL      = RoutePrefix + "/board.css"
	AdapterScriptURL = RoutePrefix + "/adapter.js"
	ConfigScriptURL  = RoutePrefix + "/config.js"
	StreamURL        = RoutePrefix + "/room/stream"
	PublishURL       = RoutePrefix + "/room/publish"
	DemoURL          = "/whiteboard"
	SchemaVersion    = "whiteboard-v1"
	CapSyncRoom      = "sync:room"

	defaultDocID     = "demo"
	defaultMinHeight = "480px"
)

const (
	EventHello        = "hello"
	EventSync         = "sync"
	EventPresence     = "presence"
	EventParticipants = "participants"
	EventPing         = "ping"
)

func DefaultCapabilities() []string { return []string{"theme:read"} }

// RoomEvent is one collaboration payload exchanged with the room hub.
type RoomEvent struct {
	Kind   string
	PID    string
	Color  string
	X, Y   float64
	Down   bool
	Count  int
	Update []byte
}

type (
	SubscribeFunc func(ctx context.Context, room string, yield func(RoomEvent) error) error
	PublishFunc   func(ctx context.Context, room, fromPID string, ev RoomEvent) error
	Option        func(*Plugin)
)

// Plugin implements [framework.Plugin] for the collaborative whiteboard.
type Plugin struct {
	devGrantAll  bool
	withDemoPage bool
	demoRoute    string
	capabilities []string
	subscribe    SubscribeFunc
	publish      PublishFunc
	manifest     pluginhost.Manifest
}

func WithRoomHub(sub SubscribeFunc, pub PublishFunc) Option {
	return func(p *Plugin) { p.subscribe, p.publish = sub, pub }
}
func WithDevGrantAll() Option { return func(p *Plugin) { p.devGrantAll = true } }
func WithCapabilities(caps ...string) Option {
	return func(p *Plugin) { p.capabilities = append([]string{}, caps...) }
}
func WithDemoPage() Option             { return func(p *Plugin) { p.withDemoPage = true } }
func WithDemoRoute(path string) Option { return func(p *Plugin) { p.demoRoute = path } }

// New constructs and validates a [Plugin].
func New(opts ...Option) *Plugin {
	p := &Plugin{
		capabilities: DefaultCapabilities(),
		manifest: pluginhost.Manifest{
			Entry:        BoardHTMLURL,
			Isolation:    pluginhost.IsolationSandboxOpaque,
			Sandbox:      []string{pluginhost.DefaultSandbox},
			Capabilities: DefaultCapabilities(),
			MinHeight:    defaultMinHeight,
			Schema:       SchemaVersion,
			Title:        "Whiteboard",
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
	if p.subscribe != nil && p.publish != nil && !slices.Contains(p.capabilities, CapSyncRoom) {
		p.capabilities = append(p.capabilities, CapSyncRoom)
	}
	p.validateConfig()
	p.manifest.Capabilities = p.capabilities
	if err := p.manifest.Validate(); err != nil {
		panic("whiteboard: invalid manifest: " + err.Error())
	}
	return p
}

func (p *Plugin) validateConfig() {
	if (p.subscribe == nil) != (p.publish == nil) {
		panic("whiteboard: room hub is half-wired — supply both halves of WithRoomHub")
	}
	if p.grantsCapability(CapSyncRoom) && (p.subscribe == nil || p.publish == nil) {
		panic("whiteboard: sync:room granted but no room hub wired " +
			"(a wildcard grant like sync:* or *:* implies it) — supply WithRoomHub " +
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
func (p *Plugin) Capabilities() []string        { return append([]string{}, p.capabilities...) }

// Init registers all asset and room routes on the app router.
func (p *Plugin) Init(app *framework.App) error {
	rt := app.Router()
	pluginhost.RegisterBrokerRoute(rt)

	srv := pluginhost.NewAssetServer(framedAssets(), RoutePrefix, []pluginhost.AssetSpec{
		{Name: "board.html", ContentType: "text/html; charset=utf-8", Framed: true},
		{Name: "board.js", ContentType: "text/javascript; charset=utf-8", Framed: true},
		{Name: "board.css", ContentType: "text/css; charset=utf-8", Framed: true},
	})
	srv.AddBytes(AdapterScriptURL, "text/javascript; charset=utf-8", false, adapterJSBytes)
	srv.AddBytes(ConfigScriptURL, "text/javascript; charset=utf-8", false, p.configScriptBytes())
	srv.Register(rt)

	rt.Get(StreamURL, http.HandlerFunc(p.handleStream))
	rt.Post(PublishURL, http.HandlerFunc(p.handlePublish))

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

func (p *Plugin) configScriptBytes() []byte {
	if p.subscribe != nil && p.publish != nil {
		return []byte("window.__gofastrWhiteboardConfig = { syncEnabled: true };\n")
	}
	return []byte("window.__gofastrWhiteboardConfig = { syncEnabled: false };\n")
}

func UIHostOption() uihost.Option {
	return uihost.WithExtraScripts(pluginhost.BrokerScriptURL, ConfigScriptURL, AdapterScriptURL)
}

// MountConfig configures [Mount].
type MountConfig struct {
	DocID     string
	MinHeight string
}

// Mount renders the whiteboard plugin mount marker.
func Mount(cfg MountConfig) render.HTML {
	if cfg.DocID == "" {
		cfg.DocID = defaultDocID
	}
	if cfg.MinHeight == "" {
		cfg.MinHeight = defaultMinHeight
	}
	return pluginhost.MountMarker(pluginhost.MountConfig{Plugin: Name, DocID: cfg.DocID, MinHeight: cfg.MinHeight})
}
