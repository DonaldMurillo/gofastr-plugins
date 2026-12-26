// Package tour ships a trusted host-page guided-tour runtime.
package tour

import (
	"context"
	"net/http"
	"strconv"
	"sync"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
)

const (
	Name          = "tour"
	Version       = "0.1.0"
	RoutePrefix   = "/__gofastr/plugin/tour"
	TourJSURL     = RoutePrefix + "/tour.js"
	TourCSSURL    = RoutePrefix + "/tour.css"
	ToursBaseURL  = RoutePrefix + "/tours"
	SeenURL       = RoutePrefix + "/seen"
	DemoURL       = "/tour"
	SchemaVersion = "tour-v1"
)

type Placement string

const (
	PlacementAuto   Placement = "auto"
	PlacementTop    Placement = "top"
	PlacementBottom Placement = "bottom"
	PlacementLeft   Placement = "left"
	PlacementRight  Placement = "right"
)

type Action struct {
	Type     string `json:"type"`
	Selector string `json:"selector,omitempty"`
	URL      string `json:"url,omitempty"`
}

type Step struct {
	Selector  string    `json:"selector"`
	Title     string    `json:"title"`
	Body      string    `json:"body"`
	Placement Placement `json:"placement"`
	Before    []Action  `json:"before,omitempty"`
	After     []Action  `json:"after,omitempty"`
	HTML      string    `json:"html,omitempty"`
	ClassName string    `json:"className,omitempty"`
}

type TourOptions struct {
	ShowProgress  *bool  `json:"showProgress,omitempty"`
	ShowDots      *bool  `json:"showDots,omitempty"`
	AllowKeyboard *bool  `json:"allowKeyboard,omitempty"`
	CloseOnEscape *bool  `json:"closeOnEscape,omitempty"`
	Backdrop      *bool  `json:"backdrop,omitempty"`
	Accent        string `json:"accent,omitempty"`
	Width         string `json:"width,omitempty"`
	ClassName     string `json:"className,omitempty"`
}

type Tour struct {
	ID      string       `json:"id"`
	Steps   []Step       `json:"steps"`
	Options *TourOptions `json:"options,omitempty"`
}

func DefaultCapabilities() []string { return []string{"tour:read", "tour:write"} }

type SeenHandler interface {
	Mark(ctx context.Context, tourID string) error
	IsSeen(ctx context.Context, tourID string) (bool, error)
}

// Plugin implements [framework.Plugin] for host-page guided tours.
type Plugin struct {
	capabilities []string
	tours        map[string]Tour
	tourOrder    []string
	seen         SeenHandler
	devGrantAll  bool
	withDemoPage bool
	mu           sync.RWMutex
}

type Option func(*Plugin)

func WithDevGrantAll() Option { return func(p *Plugin) { p.devGrantAll = true } }
func WithCapabilities(caps ...string) Option {
	return func(p *Plugin) { p.capabilities = append([]string{}, caps...) }
}
func WithSeenHandler(h SeenHandler) Option { return func(p *Plugin) { p.seen = h } }
func WithDemoPage() Option                 { return func(p *Plugin) { p.withDemoPage = true } }

func (p *Plugin) upsertTour(id string, mutate func(*Tour)) {
	if id == "" {
		return
	}
	existing, ok := p.tours[id]
	if !ok {
		p.tourOrder = append(p.tourOrder, id)
	}
	existing.ID = id
	mutate(&existing)
	p.tours[id] = existing
}

func WithTour(id string, steps []Step) Option {
	return func(p *Plugin) { p.upsertTour(id, func(t *Tour) { t.Steps = append([]Step{}, steps...) }) }
}

func WithTourOptions(id string, opts TourOptions) Option {
	return func(p *Plugin) { p.upsertTour(id, func(t *Tour) { o := opts; t.Options = &o }) }
}

func New(opts ...Option) *Plugin {
	p := &Plugin{capabilities: DefaultCapabilities(), tours: map[string]Tour{}}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	if len(p.capabilities) == 0 {
		p.capabilities = DefaultCapabilities()
	}
	if p.seen == nil {
		p.seen = newMemSeen()
	}
	return p
}

func (p *Plugin) Name() string           { return Name }
func (p *Plugin) Capabilities() []string { return append([]string{}, p.capabilities...) }

func (p *Plugin) Init(app *framework.App) error {
	rt := app.Router()
	for _, id := range p.tourOrder {
		t := p.tours[id]
		if len(t.Steps) == 0 {
			panic("tour: WithTour(" + id + ") registered with no steps")
		}
		for i, s := range t.Steps {
			if s.Selector == "" {
				panic("tour: WithTour(" + id + ") step " + strconv.Itoa(i) + " has empty selector")
			}
		}
	}

	srv := pluginhost.NewAssetServer(nil, RoutePrefix, nil)
	srv.AddBytes(TourJSURL, "text/javascript; charset=utf-8", false, tourJSBytes)
	srv.AddBytes(TourCSSURL, "text/css; charset=utf-8", false, tourCSSBytes)
	srv.Register(rt)

	rt.Get(ToursBaseURL+"/{id}", http.HandlerFunc(p.handleGetTour))
	rt.Post(SeenURL, http.HandlerFunc(p.handleMarkSeen))
	rt.Get(SeenURL, http.HandlerFunc(p.handleQuerySeen))

	if p.withDemoPage {
		rt.Get(DemoURL, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Security-Policy",
				"default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; frame-ancestors 'self'; base-uri 'self'")
			render.RespondHTML(w, p.renderDemo(r))
		}))
	}
	return nil
}

func (p *Plugin) Tour(id string) (Tour, bool) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	t, ok := p.tours[id]
	return t, ok
}

func (p *Plugin) Tours() []string {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return append([]string{}, p.tourOrder...)
}

func (p *Plugin) allow(r *http.Request, cap string) bool {
	return p.devGrantAll || pluginhost.Allow(r.Context(), p.capabilities, cap)
}

func UIHostOption() uihost.Option { return uihost.WithExtraScripts(TourJSURL) }
