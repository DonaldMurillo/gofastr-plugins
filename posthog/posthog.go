// Package posthog integrates PostHog first-party through battery/relay,
// a host bootstrap script, and a same-origin whoami identity endpoint.
package posthog

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/DonaldMurillo/gofastr/battery/relay"
	"github.com/DonaldMurillo/gofastr/core/handler"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
)

//go:embed boot.js
var bootTemplate []byte

const configPlaceholder = "__GOFASTR_POSTHOG_CONFIG__"

// Config configures a PostHog [Plugin]. Key is required.
type Config struct {
	Key            string
	Region         string
	SelfHost       string
	Path           string
	SessionReplay  bool
	RespectDNT     bool
	PersonProfiles string
	Identify       func(*http.Request) (string, bool)
}

type hosts struct{ assets, ingest, ui string }

func regionHosts(region string) (hosts, bool) {
	switch region {
	case "us":
		return hosts{"https://us-assets.i.posthog.com", "https://us.i.posthog.com", "https://us.posthog.com"}, true
	case "eu":
		return hosts{"https://eu-assets.i.posthog.com", "https://eu.i.posthog.com", "https://eu.posthog.com"}, true
	}
	return hosts{}, false
}

// Plugin is the packaged PostHog integration implementing [framework.Plugin].
type Plugin struct {
	*relay.Relay
	cfg Config
	ui  string
	js  []byte
	url string
}

// New validates cfg and constructs the Plugin, panicking with a "posthog:" prefix on invalid config.
func New(cfg Config) *Plugin { return newWithUpstreams(cfg, "", "") }

func newWithUpstreams(cfg Config, assetsUpstream, ingestUpstream string) *Plugin {
	if cfg.Key == "" {
		panic("posthog: Config.Key is required: the project API key (phc_...)")
	}
	switch cfg.PersonProfiles {
	case "", "identified_only", "always", "never":
	default:
		panic(fmt.Sprintf("posthog: Config.PersonProfiles %q is invalid: use \"identified_only\", \"always\", or \"never\" (empty for the posthog-js default)", cfg.PersonProfiles))
	}
	if strings.HasPrefix(cfg.Key, "phx_") || strings.HasPrefix(cfg.Key, "sk_") {
		panic("posthog: Config.Key looks like a personal (phx_) or server (sk_) key: those are secrets and would ship in the served bootstrap; use the public project API key (phc_...)")
	}
	if cfg.SelfHost != "" && cfg.Region != "" {
		panic("posthog: Config.SelfHost and Config.Region are mutually exclusive: a self-hosted instance has no region")
	}
	region := cfg.Region
	if region == "" {
		region = "us"
	}
	h, ok := regionHosts(region)
	if !ok {
		panic(fmt.Sprintf("posthog: Config.Region %q is invalid: use \"us\" or \"eu\"", cfg.Region))
	}
	if cfg.SelfHost != "" {
		h = hosts{cfg.SelfHost, cfg.SelfHost, cfg.SelfHost}
	}
	assets, ingest := h.assets, h.ingest
	if assetsUpstream != "" {
		assets = assetsUpstream
	}
	if ingestUpstream != "" {
		ingest = ingestUpstream
	}
	var maxBody int64
	if cfg.SessionReplay {
		maxBody = 64 << 20
	}

	p := &Plugin{cfg: cfg, ui: h.ui}
	methods := []string{http.MethodGet, http.MethodPost}
	p.Relay = relay.New(relay.Config{
		Path: cfg.Path,
		Routes: []relay.Route{
			{Prefix: "ph-assets/", Upstream: assets, Methods: methods, CacheOK: true},
			{Prefix: "ph/", Upstream: ingest, Methods: methods, MaxBodyBytes: maxBody},
		},
	})
	cfgJSON, err := json.Marshal(bootConfig{
		APIKey: cfg.Key, Mount: p.Base(), UIHost: h.ui, RespectDNT: cfg.RespectDNT, PersonProfiles: cfg.PersonProfiles,
	})
	if err != nil {
		panic(fmt.Sprintf("posthog: encoding boot config: %v", err))
	}
	rendered := bytes.Replace(bootTemplate, []byte(configPlaceholder), cfgJSON, 1)
	if bytes.Equal(rendered, bootTemplate) {
		panic("posthog: boot.js no longer carries the " + configPlaceholder + " token")
	}
	p.js = rendered
	p.url = uihost.ScriptURL(p.Base()+"/boot.js", p.js)
	return p
}

type bootConfig struct {
	APIKey         string `json:"apiKey"`
	Mount          string `json:"mount"`
	UIHost         string `json:"uiHost"`
	RespectDNT     bool   `json:"respectDNT"`
	PersonProfiles string `json:"personProfiles,omitempty"`
}

func (p *Plugin) Name() string { return "posthog" }

func (p *Plugin) Init(app *framework.App) error {
	if err := p.Relay.Init(app); err != nil {
		return err
	}
	app.Router().Get(p.Base()+"/boot.js", uihost.ScriptHandler(p.js))
	app.Router().Get(p.Base()+"/whoami", http.HandlerFunc(p.whoami))
	return nil
}

// ScriptURL returns the versioned URL of the rendered bootstrap script.
func (p *Plugin) ScriptURL() string { return p.url }

// Attach registers the bootstrap script on the host.
func (p *Plugin) Attach(h interface{ RegisterExternalScript(string) error }) error {
	return h.RegisterExternalScript(p.ScriptURL())
}

func (p *Plugin) whoami(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	var id any
	if p.cfg.Identify != nil {
		if s, ok := p.cfg.Identify(r); ok {
			id = s
		}
	} else if u, ok := handler.GetUser(r.Context()); ok && u != nil {
		switch v := u.(type) {
		case string:
			id = v
		case interface{ GetID() string }:
			id = v.GetID()
		case fmt.Stringer:
			id = v.String()
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"id": id})
}
