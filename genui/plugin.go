// Package genui is the GoFastr generative-UI plugin: a model composes a view
// out of a fixed registry of components host-side, validated before storage
// and again inside an opaque-origin sandboxed frame (connect-src 'none').
package genui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/DonaldMurillo/gofastr-plugins/pluginhost"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
)

const (
	Name               = "genui"
	Version            = "0.1.0"
	RoutePrefix        = "/__gofastr/plugin/genui"
	FrameHTMLURL       = RoutePrefix + "/genui.html"
	GenuiJSURL         = RoutePrefix + "/genui.js"
	GenuiCSSURL        = RoutePrefix + "/genui.css"
	AdapterScriptURL   = RoutePrefix + "/adapter.js"
	ConfigScriptURL    = RoutePrefix + "/config.js"
	ComposeURL         = RoutePrefix + "/compose"
	CompositionBaseURL = RoutePrefix + "/composition"
	DemoURL            = "/genui"
	SchemaVersion      = "genui-v1"
	CapCompose         = "genui:compose"

	defaultDocID     = "demo"
	defaultMinHeight = "360px"
	maxEnvelopeBytes = int64(16 << 10)
	maxPromptRunes   = 2000
	compositionCap   = 64

	statePending = "pending"
	stateReady   = "ready"
	stateFailed  = "failed"
)

func DefaultCapabilities() []string { return []string{CapCompose, "theme:read"} }
func DefaultActions() []string      { return []string{"export"} }

// Plugin implements [framework.Plugin] for bounded generative UI.
type Plugin struct {
	manifest     pluginhost.Manifest
	capabilities []string
	actions      []string
	composer     Composer
	store        compositionStore
	devGrantAll  bool
	withDemoPage bool
}

type Option func(*Plugin)

func WithCapabilities(caps ...string) Option {
	return func(p *Plugin) { p.capabilities = slices.Clone(caps) }
}
func WithActions(actions ...string) Option {
	return func(p *Plugin) { p.actions = slices.Clone(actions) }
}
func WithComposer(c Composer) Option { return func(p *Plugin) { p.composer = c } }
func WithDevGrantAll() Option        { return func(p *Plugin) { p.devGrantAll = true } }

// New constructs and validates a Plugin.
func New(opts ...Option) *Plugin {
	p := &Plugin{
		capabilities: DefaultCapabilities(),
		actions:      DefaultActions(),
		composer:     FixtureComposer{},
		manifest: pluginhost.Manifest{
			Entry:     FrameHTMLURL,
			Isolation: pluginhost.IsolationSandboxOpaque,
			Sandbox:   []string{pluginhost.DefaultSandbox},
			MinHeight: defaultMinHeight,
			Schema:    SchemaVersion,
			Title:     "Generative UI",
		},
	}
	p.store.reset()
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	for i, a := range p.actions {
		if strings.TrimSpace(a) == "" {
			panic("genui: empty action name in allow-list (WithActions)")
		}
		if slices.Contains(p.actions[i+1:], a) {
			panic("genui: duplicate action in allow-list: " + a)
		}
	}
	if len(p.capabilities) == 0 {
		p.capabilities = DefaultCapabilities()
	}
	if p.composer == nil {
		p.composer = FixtureComposer{}
	}
	p.manifest.Capabilities = p.capabilities
	if err := p.manifest.Validate(); err != nil {
		panic("genui: invalid manifest: " + err.Error())
	}
	return p
}

func (p *Plugin) Name() string                  { return Name }
func (p *Plugin) Manifest() pluginhost.Manifest { return p.manifest }
func (p *Plugin) Capabilities() []string        { return slices.Clone(p.capabilities) }
func (p *Plugin) Actions() []string             { return slices.Clone(p.actions) }

func (p *Plugin) Init(app *framework.App) error {
	rt := app.Router()
	pluginhost.RegisterBrokerRoute(rt)

	srv := pluginhost.NewAssetServer(framedAssets(), RoutePrefix, []pluginhost.AssetSpec{
		{Name: "genui.html", ContentType: "text/html; charset=utf-8", Framed: true},
		{Name: "genui.js", ContentType: "text/javascript; charset=utf-8", Framed: true},
		{Name: "genui.css", ContentType: "text/css; charset=utf-8", Framed: true},
	})
	srv.AddBytes(AdapterScriptURL, "text/javascript; charset=utf-8", false, adapterJSBytes)
	srv.AddBytes(ConfigScriptURL, "text/javascript; charset=utf-8", false, p.configScriptBytes())
	srv.Register(rt)

	rt.Post(ComposeURL, http.HandlerFunc(p.handleCompose))
	rt.Get(CompositionBaseURL+"/{id}", http.HandlerFunc(p.handleGetComposition))

	if p.withDemoPage {
		rt.Get(DemoURL, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	b, err := json.Marshal(struct {
		Actions  []string `json:"actions"`
		Registry []string `json:"registry"`
	}{p.actions, DefaultRegistry().Names()})
	if err != nil {
		panic("genui: marshal frame config: " + err.Error())
	}
	return []byte("window.__gofastrGenuiConfig = " + string(b) + ";\n")
}

func UIHostOption() uihost.Option {
	return uihost.WithExtraScripts(pluginhost.BrokerScriptURL, ConfigScriptURL, AdapterScriptURL)
}

type MountConfig struct {
	DocID, MinHeight, Capabilities string
}

func Mount(cfg MountConfig) render.HTML {
	if cfg.DocID == "" {
		cfg.DocID = defaultDocID
	}
	if cfg.MinHeight == "" {
		cfg.MinHeight = defaultMinHeight
	}
	return pluginhost.MountMarker(pluginhost.MountConfig{
		Plugin: Name, DocID: cfg.DocID, MinHeight: cfg.MinHeight, Capabilities: cfg.Capabilities,
	})
}

type compositionRecord struct {
	state string
	tree  Composition
	err   string
}

type compositionStore struct {
	mu    sync.Mutex
	order []string
	byID  map[string]compositionRecord
}

func (s *compositionStore) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.order, s.byID = nil, make(map[string]compositionRecord)
}

func (s *compositionStore) add(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.order = append(s.order, id)
	s.byID[id] = compositionRecord{state: statePending}
	for len(s.order) > compositionCap {
		delete(s.byID, s.order[0])
		s.order = s.order[1:]
	}
}

func (s *compositionStore) set(id string, rec compositionRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.byID[id]; ok {
		s.byID[id] = rec
	}
}

func (s *compositionStore) get(id string) (compositionRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.byID[id]
	return rec, ok
}

func (s *compositionStore) len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.byID)
}

func newCompositionID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("genui: composition id: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

func (p *Plugin) handleCompose(w http.ResponseWriter, r *http.Request) {
	if !p.allow(r, CapCompose) {
		pluginhost.WriteCapabilityDenied(w, CapCompose)
		return
	}
	var body struct {
		Prompt string `json:"prompt"`
	}
	if !decodeEnvelope(w, r, &body) {
		return
	}
	prompt := strings.TrimSpace(body.Prompt)
	if prompt == "" {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_PROMPT", "prompt is empty")
		return
	}
	if utf8.RuneCountInString(prompt) > maxPromptRunes {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_PROMPT", "prompt exceeds the %d-rune cap", maxPromptRunes)
		return
	}
	id := newCompositionID()
	p.store.add(id)
	go p.runComposition(id, prompt)
	writeJSON(w, http.StatusOK, map[string]string{"id": id})
}

func (p *Plugin) runComposition(id, prompt string) {
	comp, err := p.composer.Compose(WithActionsContext(context.Background(), p.actions), prompt, DefaultRegistry())
	if err != nil {
		p.store.set(id, compositionRecord{state: stateFailed, err: err.Error()})
		return
	}
	if verr := Validate(comp, DefaultRegistry(), p.actions); verr != nil {
		p.store.set(id, compositionRecord{state: stateFailed, err: verr.Error()})
		return
	}
	p.store.set(id, compositionRecord{state: stateReady, tree: comp})
}

func (p *Plugin) handleGetComposition(w http.ResponseWriter, r *http.Request) {
	if !p.allow(r, CapCompose) {
		pluginhost.WriteCapabilityDenied(w, CapCompose)
		return
	}
	id := r.PathValue("id")
	if id == "" {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_ID", "composition id is required")
		return
	}
	rec, ok := p.store.get(id)
	if !ok {
		writeJSONError(w, http.StatusNotFound, "E_NOT_FOUND", "no such composition")
		return
	}
	switch rec.state {
	case statePending:
		writeJSON(w, http.StatusOK, map[string]string{"state": statePending})
	case stateReady:
		writeJSON(w, http.StatusOK, struct {
			State string      `json:"state"`
			Tree  Composition `json:"tree"`
		}{stateReady, rec.tree})
	default:
		writeJSON(w, http.StatusOK, struct {
			State string `json:"state"`
			Error string `json:"error"`
		}{stateFailed, rec.err})
	}
}

func decodeEnvelope(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxEnvelopeBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_JSON", "%s", err.Error())
		return false
	}
	rest, err := io.ReadAll(io.MultiReader(dec.Buffered(), r.Body))
	if err != nil || len(strings.TrimSpace(string(rest))) > 0 {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_JSON", "trailing data after the JSON value")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, code, format string, args ...any) {
	writeJSON(w, status, map[string]string{"error": code, "message": fmt.Sprintf(format, args...)})
}
