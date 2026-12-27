// Package geomap ships a trusted host-page interactive vector map built on
// MapLibre GL + OpenFreeMap tiles (no iframe sandbox: tiles and web worker
// require host-page origin + CSP).
package geomap

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
)

const (
	Name             = "map"
	Version          = "0.3.0"
	RoutePrefix      = "/__gofastr/plugin/map"
	MapJSURL         = RoutePrefix + "/map.js"
	MapCSSURL        = RoutePrefix + "/map.css"
	SaveURL          = RoutePrefix + "/save"
	GeocodeURL       = RoutePrefix + "/geocode"
	DemoURL          = "/map"
	SchemaVersion    = "map-v1"
	CapGeocode       = "geocode:search"
	defaultDocID     = "demo"
	defaultDocField  = "map_doc"
	defaultMinHeight = "360px"
	defaultStyleBase = "https://tiles.openfreemap.org/styles/"

	hostPageCSP = "default-src 'self';" +
		"connect-src 'self' https://tiles.openfreemap.org;" +
		"img-src 'self' data: blob: https://tiles.openfreemap.org;" +
		"worker-src blob:;child-src blob:;" +
		"style-src 'self' 'unsafe-inline';script-src 'self' 'unsafe-inline';" +
		"frame-ancestors 'self';base-uri 'self'"
)

func DefaultCapabilities() []string { return []string{"document:read", "document:write", "theme:read"} }

type mapDoc struct {
	Lat     float64     `json:"lat"`
	Lng     float64     `json:"lng"`
	Zoom    float64     `json:"zoom"`
	Markers []mapMarker `json:"markers"`
}

type mapMarker struct {
	ID    string  `json:"id"`
	Lat   float64 `json:"lat"`
	Lng   float64 `json:"lng"`
	Label string  `json:"label,omitempty"`
}

type Plugin struct {
	devGrantAll   bool
	withDemoPage  bool
	capabilities  []string
	defaultConfig MapConfig
	saveHandler   func(ctx context.Context, req SaveRequest) error
	mu            sync.RWMutex
	docs          map[string]mapDoc

	searchEnabled   bool
	geocoder        Geocoder
	geocodeEndpoint string
	geocodeUA       string
	geocodeClient   *http.Client
	geoMu           sync.Mutex
	geoNext         time.Time
	geoCache        map[string]geoCacheEntry
}

type Option func(*Plugin)

func WithDevGrantAll() Option { return func(p *Plugin) { p.devGrantAll = true } }
func WithCapabilities(c ...string) Option {
	return func(p *Plugin) { p.capabilities = slices.Clone(c) }
}
func WithDemoPage() Option { return func(p *Plugin) { p.withDemoPage = true } }
func WithSaveHandler(fn func(ctx context.Context, req SaveRequest) error) Option {
	return func(p *Plugin) { p.saveHandler = fn }
}
func WithCenter(lat, lng float64) Option {
	return func(p *Plugin) { p.defaultConfig.Center = geoPoint{lat, lng} }
}
func WithZoom(z float64) Option {
	return func(p *Plugin) {
		if z >= 0 {
			p.defaultConfig.Zoom = z
		}
	}
}
func WithMinZoom(z float64) Option { return func(p *Plugin) { p.defaultConfig.MinZoom = z } }
func WithMaxZoom(z float64) Option { return func(p *Plugin) { p.defaultConfig.MaxZoom = z } }
func WithStyle(name string) Option {
	return func(p *Plugin) {
		if name != "" {
			p.defaultConfig.Style = name
		}
	}
}
func WithStyleBaseURL(u string) Option {
	return func(p *Plugin) {
		if u != "" {
			p.defaultConfig.StyleBaseURL = u
		}
	}
}
func WithStyles(names ...string) Option {
	return func(p *Plugin) { p.defaultConfig.Styles = slices.Clone(names) }
}
func WithReadOnly() Option { return func(p *Plugin) { p.defaultConfig.ReadOnly = true } }
func WithMarkers(m []mapMarker) Option {
	return func(p *Plugin) { p.defaultConfig.Markers = slices.Clone(m) }
}
func WithTheme(theme string) Option {
	return func(p *Plugin) {
		if theme != "" {
			p.defaultConfig.Theme = theme
		}
	}
}
func WithoutGeolocateControl() Option { return func(p *Plugin) { p.defaultConfig.Geolocate = false } }
func WithoutScaleControl() Option     { return func(p *Plugin) { p.defaultConfig.Scale = false } }
func WithClustering() Option          { return func(p *Plugin) { p.defaultConfig.Cluster = true } }
func WithClusterRadius(px float64) Option {
	return func(p *Plugin) {
		if px > 0 {
			p.defaultConfig.ClusterRadius = px
		}
	}
}
func WithClusterMaxZoom(z float64) Option {
	return func(p *Plugin) { p.defaultConfig.ClusterMaxZoom = z }
}
func WithMapConfig(cfg MapConfig) Option { return func(p *Plugin) { p.defaultConfig = cfg } }

func New(opts ...Option) *Plugin {
	p := &Plugin{
		capabilities: DefaultCapabilities(),
		docs:         make(map[string]mapDoc),
		defaultConfig: MapConfig{
			Center: geoPoint{20, 0}, Zoom: 2, MaxZoom: 19,
			Style: "liberty", StyleBaseURL: defaultStyleBase, Styles: []string{"liberty", "positron", "dark"},
			Theme: "auto", Geolocate: true, Scale: true, ClusterRadius: 50, ClusterMaxZoom: 14,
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
	p.initSearch()
	if strings.TrimSpace(p.defaultConfig.Style) == "" {
		panic("geomap: style must be a non-empty name or URL (set via WithStyle)")
	}
	if strings.TrimSpace(p.defaultConfig.StyleBaseURL) == "" {
		p.defaultConfig.StyleBaseURL = defaultStyleBase
	}
	if len(p.defaultConfig.Styles) == 0 {
		p.defaultConfig.Styles = []string{"liberty", "positron", "dark"}
	}
	for _, s := range p.defaultConfig.Styles {
		if strings.TrimSpace(s) == "" {
			panic("geomap: WithStyles must not contain empty entries")
		}
	}
	return p
}

func (p *Plugin) Name() string             { return Name }
func (p *Plugin) DefaultConfig() MapConfig { return p.defaultConfig }
func (p *Plugin) Capabilities() []string   { return slices.Clone(p.capabilities) }

func (p *Plugin) Init(app *framework.App) error {
	rt := app.Router()
	srv := pluginhost.NewAssetServer(nil, RoutePrefix, nil)
	srv.AddBytes(MapJSURL, "text/javascript; charset=utf-8", false, mapJSBytes)
	srv.AddBytes(MapCSSURL, "text/css; charset=utf-8", false, mapCSSBytes)
	srv.Register(rt)
	rt.Post(SaveURL, http.HandlerFunc(p.handleSave))
	if p.searchEnabled {
		rt.Get(GeocodeURL, http.HandlerFunc(p.handleGeocode))
	}
	if p.withDemoPage {
		rt.Get(DemoURL, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Security-Policy", hostPageCSP)
			render.RespondHTML(w, p.renderDemo(r))
		}))
	}
	return nil
}

func (p *Plugin) LoadDoc(_ context.Context, docID string) (string, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	d, found := p.docs[docID]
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
	defer p.mu.Unlock()
	p.docs[req.DocID] = mapDoc{Lat: req.Lat, Lng: req.Lng, Zoom: req.Zoom, Markers: req.Markers}
	return nil
}

func UIHostOption() uihost.Option { return uihost.WithExtraScripts(MapJSURL) }

type MountConfig struct {
	DocID, DocField, MinHeight, Doc string
}

func (p *Plugin) Mount(cfg MountConfig) render.HTML {
	if cfg.DocID == "" {
		cfg.DocID = defaultDocID
	}
	if cfg.DocField == "" {
		cfg.DocField = defaultDocField
	}
	if cfg.MinHeight == "" {
		cfg.MinHeight = defaultMinHeight
	}
	cfgJSON, err := json.Marshal(p.defaultConfig)
	if err != nil {
		panic("geomap: marshal mount config: " + err.Error())
	}
	var b strings.Builder
	b.WriteString(`<div data-fui-geomap data-doc-id="` + render.Escape(cfg.DocID) +
		`" data-doc-field="` + render.Escape(cfg.DocField) +
		`" data-save-url="` + render.Escape(SaveURL) +
		`" data-min-height="` + render.Escape(cfg.MinHeight) +
		`" data-config="` + render.Escape(string(cfgJSON)) + `"`)
	if cfg.Doc != "" {
		b.WriteString(` data-doc="` + render.Escape(cfg.Doc) + `"`)
	}
	b.WriteString(` style="min-height:` + render.Escape(cfg.MinHeight) +
		`"></div><input type="hidden" name="` + render.Escape(cfg.DocField) + `">`)
	return render.HTML(b.String())
}

type geoPoint struct {
	Lat float64 `json:"lat"`
	Lng float64 `json:"lng"`
}

type MapConfig struct {
	Center         geoPoint    `json:"center"`
	Zoom           float64     `json:"zoom"`
	MinZoom        float64     `json:"minZoom"`
	MaxZoom        float64     `json:"maxZoom"`
	Style          string      `json:"style"`
	StyleBaseURL   string      `json:"styleBaseURL"`
	Styles         []string    `json:"styles"`
	ReadOnly       bool        `json:"readOnly"`
	Markers        []mapMarker `json:"markers"`
	Theme          string      `json:"theme"`
	Geolocate      bool        `json:"geolocate"`
	Scale          bool        `json:"scale"`
	SearchURL      string      `json:"searchURL"`
	Cluster        bool        `json:"cluster"`
	ClusterRadius  float64     `json:"clusterRadius"`
	ClusterMaxZoom float64     `json:"clusterMaxZoom"`
}

var ErrConflict = errors.New("geomap: save conflict")

type SaveRequest struct {
	DocID         string
	Lat, Lng      float64
	Zoom          float64
	Markers       []mapMarker
	SchemaVersion string
}
