// Command relayboard is the PostHog analytics recipe (first-party relay, auth-backed whoami, A/B hero, server-side /beta gate).
package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/DonaldMurillo/gofastr-plugins/posthog"
	"github.com/DonaldMurillo/gofastr-plugins/recipes/relayboard/sitefooter"
	"github.com/DonaldMurillo/gofastr-plugins/recipes/relayboard/siteheader"
	"github.com/DonaldMurillo/gofastr/battery/auth"
	appui "github.com/DonaldMurillo/gofastr/core-ui/app"
	"github.com/DonaldMurillo/gofastr/core-ui/html"
	"github.com/DonaldMurillo/gofastr/core/featureflag"
	"github.com/DonaldMurillo/gofastr/core/handler"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/headless"
	"github.com/DonaldMurillo/gofastr/framework/ui"
	uitheme "github.com/DonaldMurillo/gofastr/framework/ui/theme"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
	_ "github.com/DonaldMurillo/gofastr/sqlite/stdlib"
)

type config struct {
	addr, dbPath, postHogKey, postHogHost string
}

func configFromEnv() config {
	return config{
		addr:        envDefault("ADDR", ":8099"),
		dbPath:      envDefault("RELAYBOARD_DB", filepath.Join(os.TempDir(), "relayboard.db")),
		postHogKey:  os.Getenv("POSTHOG_KEY"),
		postHogHost: envDefault("POSTHOG_HOST", "http://localhost"),
	}
}

func envDefault(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

func openDB(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		return nil, err
	}
	if path == ":memory:" {
		db.SetMaxOpenConns(1)
	}
	return db, nil
}

func siteHeader(ctx context.Context) render.HTML {
	links := []siteheader.Link{{Label: "Pricing", Href: "/pricing"}, {Label: "Beta", Href: "/beta"}}
	cta := siteheader.Link{Label: "Sign in", Href: "/account"}
	actions := ui.ThemeToggle(ui.ThemeToggleConfig{Variant: ui.ThemeToggleIcon})
	if u, ok := handler.GetUser(ctx); ok && u != nil {
		links = append(links, siteheader.Link{Label: "Account", Href: "/account"})
		cta = siteheader.Link{}
		actions = render.Join(ui.SignOut(ui.SignOutConfig{Next: "/", Ctx: ctx}), actions)
	}
	return siteheader.Render(siteheader.Config{Ctx: ctx, Name: "RelayBoard", Links: links, CTA: cta, Actions: actions})
}

func siteFooter() render.HTML {
	return sitefooter.Render(sitefooter.Config{
		Name: "RelayBoard",
		Columns: []sitefooter.Column{
			{Title: "Product", Links: []sitefooter.Link{{Label: "Pricing", Href: "/pricing"}, {Label: "Beta", Href: "/beta"}}},
			{Title: "Account", Links: []sitefooter.Link{{Label: "Sign in", Href: "/account"}}},
		},
	})
}

type landing struct{}

func (*landing) ScreenTitle(context.Context) string { return "" }
func (*landing) Render() render.HTML {
	return render.Join(
		ui.Hero(ui.HeroConfig{
			Title:    "RelayBoard",
			Subtitle: "Dashboards that never leak a byte to a third party.",
			Actions: []render.HTML{
				ui.LinkButton(ui.LinkButtonConfig{Label: "See pricing", Href: "/pricing"}),
				ui.LinkButton(ui.LinkButtonConfig{Label: "Sign up", Href: "/account", Variant: ui.ButtonSecondary}),
			},
		}),
		ui.Section(ui.SectionConfig{Heading: "Why RelayBoard"},
			ui.Grid(ui.GridConfig{Min: "14rem"},
				ui.Card(ui.CardConfig{Heading: "First-party wire", Description: "Analytics scripts and beacons ride your own origin through the relay. The strict CSP stays exactly as shipped."}),
				ui.Card(ui.CardConfig{Heading: "Real identity", Description: "Signing in merges the anonymous visitor into the person your vendor already tracked. No manual stitching."}),
				ui.Card(ui.CardConfig{Heading: "Server-side gates", Description: "Feature flags answer before the page renders, through a forty-line stdlib adapter. No flash of the wrong page."}),
			),
		),
	)
}

type pricing struct{}

func (*pricing) ScreenTitle(context.Context) string { return "Pricing" }
func (*pricing) Render() render.HTML {
	plan := func(heading, copy string, footer render.HTML) render.HTML {
		return ui.Card(ui.CardConfig{Heading: heading, HeadingLevel: 2, Footer: footer},
			html.Paragraph(html.TextConfig{}, render.Text(copy)))
	}
	buy := func(label, plan, price string) render.HTML {
		return ui.Button(ui.ButtonConfig{Label: label, ExtraAttrs: html.Attrs{"data-buy": plan, "data-price": price}})
	}
	return render.Join(
		ui.PageHeader(ui.PageHeaderConfig{Title: "Pricing", Subtitle: "Every plan keeps your traffic on your origin."}),
		ui.Grid(ui.GridConfig{Min: "15rem"},
			plan("Free", "Relay one vendor. Forever free.", ""),
			plan("Pro — $19/mo", "Unlimited vendors, session replay, priority relay.", buy("Buy Pro", "pro", "19")),
			plan("Team — $49/mo", "Everything in Pro, five seats.", buy("Buy Team", "team", "49")),
		),
	)
}

type account struct{}

func (*account) ScreenTitle(context.Context) string { return "Account" }
func (a *account) Render() render.HTML              { return a.RenderCtx(context.Background()) }
func (*account) RenderCtx(ctx context.Context) render.HTML {
	if u, ok := handler.GetUser(ctx); ok && u != nil {
		var items []ui.DetailItem
		if eu, ok := u.(interface{ GetEmail() string }); ok {
			items = append(items, ui.DetailItem{Label: "Email", Value: render.Text(eu.GetEmail())})
		}
		if iu, ok := u.(interface{ GetID() string }); ok {
			items = append(items, ui.DetailItem{Label: "User id", Value: render.Text(iu.GetID())})
		}
		return render.Join(
			ui.PageHeader(ui.PageHeaderConfig{Title: "Account", Subtitle: "This is the identity PostHog sees: the whoami endpoint returns the same id."}),
			ui.Card(ui.CardConfig{Heading: "Signed in", HeadingLevel: 2, Footer: ui.SignOut(ui.SignOutConfig{Next: "/", Ctx: ctx})},
				ui.DetailList(ui.DetailListConfig{Items: items})),
		)
	}
	emailField := func(id, ac string) render.HTML {
		return ui.FormField(ui.FormFieldConfig{Label: "Email", For: id, Required: true,
			Input: func(c headless.FieldControl) render.HTML {
				return ui.Control(ui.ControlConfig{Field: c, Type: "email", Name: "email", AutoComplete: ac})
			}})
	}
	passwordField := func(id, ac string) render.HTML {
		return ui.FormField(ui.FormFieldConfig{Label: "Password", For: id, Required: true,
			Input: func(c headless.FieldControl) render.HTML {
				return ui.PasswordInput(ui.PasswordInputConfig{Field: c, Name: "password", Autocomplete: ac})
			}})
	}
	var registered render.HTML
	if appui.QueryFromContext(ctx).Get("registered") == "1" {
		registered = ui.Callout(ui.CalloutConfig{Title: "Now log in", Variant: ui.StatusInfo},
			render.Text("If that address was new, the account exists. Log in with it below to merge your analytics profile."))
	}
	return render.Join(
		ui.PageHeader(ui.PageHeaderConfig{Title: "Account", Subtitle: "Logging in merges your anonymous analytics profile into a real person."}),
		registered,
		ui.Grid(ui.GridConfig{Min: "18rem"},
			ui.Card(ui.CardConfig{Heading: "Create an account", HeadingLevel: 2},
				ui.Form(ui.FormConfig{Action: "/auth/register", SubmitLabel: "Create account", Ctx: ctx},
					html.Input(html.InputConfig{Type: "hidden", Name: "next", Value: "/account?registered=1"}),
					emailField("reg-email", "email"), passwordField("reg-password", "new-password"))),
			ui.Card(ui.CardConfig{Heading: "Log in", HeadingLevel: 2},
				ui.Form(ui.FormConfig{Action: "/auth/login", SubmitLabel: "Log in", Ctx: ctx},
					emailField("login-email", "email"), passwordField("login-password", "current-password"))),
		),
	)
}

type beta struct{ enabled func(context.Context) bool }

func (*beta) ScreenTitle(context.Context) string { return "Beta" }
func (b *beta) Render() render.HTML              { return b.RenderCtx(context.Background()) }
func (b *beta) RenderCtx(ctx context.Context) render.HTML {
	title, marker, calloutTitle, variant, msg :=
		"Beta is invite-only", "no", "Not yet", ui.StatusNeutral,
		"The beta-access flag decided this server-side, before the page rendered. Sign in and ask PostHog nicely."
	if b.enabled != nil && b.enabled(ctx) {
		title, marker, calloutTitle, variant, msg =
			"Welcome to the beta", "yes", "You're in", ui.StatusSuccess,
			"PostHog said yes to this user: the render was gated server-side, before any HTML left the process."
	}
	return render.Join(
		ui.PageHeader(ui.PageHeaderConfig{Title: title, Eyebrow: "Beta"}),
		html.Div(html.DivConfig{ExtraAttrs: html.Attrs{"data-beta": marker}},
			ui.Callout(ui.CalloutConfig{Title: calloutTitle, Variant: variant}, render.Text(msg))),
	)
}

// phFlagStore queries self-hosted PostHog POST {host}/flags/?v=2.
type phFlagStore struct{ host, key string }

func (s phFlagStore) Get(ctx context.Context, key string) (*featureflag.Flag, error) {
	subject := featureflag.FromContext(ctx).UserID
	if subject == "" {
		subject = "anonymous"
	}
	body, _ := json.Marshal(map[string]any{"api_key": s.key, "distinct_id": subject})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.host+"/flags/?v=2", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var out struct {
		Flags map[string]struct {
			Enabled bool `json:"enabled"`
		} `json:"flags"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&out); err != nil {
		return nil, err
	}
	v, found := out.Flags[key]
	if !found {
		return nil, nil
	}
	return &featureflag.Flag{Key: key, Enabled: v.Enabled, Rollout: 100}, nil
}

func flagContextMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ec featureflag.EvalContext
		if u, ok := handler.GetUser(r.Context()); ok && u != nil {
			if au, ok := u.(auth.User); ok {
				ec.UserID = au.GetID()
			}
		}
		next.ServeHTTP(w, r.WithContext(featureflag.WithContext(r.Context(), ec)))
	})
}

var abJS = []byte(`(function () {
  'use strict';
  function applyVariant() {
    var ph = window.posthog;
    if (!ph || !ph.getFeatureFlag) return;
    var v = ph.getFeatureFlag('hero-copy-test');
    if (!v || location.pathname !== '/') return;
    var h1 = document.querySelector('[data-cui-comp="ui-hero"] h1');
    if (!h1) return;
    h1.textContent = v === 'punchy' ? 'Ship analytics without leaving your origin' : 'RelayBoard';
    h1.setAttribute('data-ab-variant', v);
  }
  var t = setInterval(function () {
    if (window.posthog && window.posthog.onFeatureFlags) {
      clearInterval(t);
      window.posthog.onFeatureFlags(applyVariant);
      applyVariant();
    }
  }, 200);
  window.addEventListener('gofastr:navigate', function () { setTimeout(applyVariant, 100); });
  document.addEventListener('click', function (e) {
    var b = e.target && e.target.closest && e.target.closest('[data-buy]');
    if (!b || !window.posthog) return;
    window.posthog.capture('purchase', {
      plan: b.getAttribute('data-buy'),
      value: Number(b.getAttribute('data-price')),
    });
    b.textContent = 'Purchased ✓';
  });
})();`)

type relayboard struct{ phMount string }

func newApp(db *sql.DB, cfg config) (*framework.App, *relayboard, error) {
	uiApp := appui.NewApp("RelayBoard")
	uiApp.WithTheme(uitheme.Default(uitheme.Overrides{
		Primary: "#0F766E",
		Dark:    &uitheme.Overrides{Primary: "#5EEAD4"},
	}).Extend(siteheader.Tokens))
	layout := appui.NewLayout("site", appui.LayoutSpec{}, func(ctx context.Context, l *appui.LayoutTree) render.HTML {
		return ui.Stack(ui.StackConfig{Screen: true, StickyHeader: true, Gap: ui.GapNone},
			siteHeader(ctx),
			ui.Container(ui.ContainerConfig{Width: ui.ContainerPage, Pad: ui.ContainerPadPage}, l.Primary()),
			siteFooter(),
		)
	})
	uiApp.SetDefaultLayout(layout)
	gate := &beta{}
	uiApp.Register("/", &landing{}, layout)
	uiApp.Register("/pricing", &pricing{}, layout)
	uiApp.Register("/account", &account{}, layout)
	uiApp.Register("/beta", gate, layout)

	host := uihost.New(uiApp)
	fw := framework.NewUIHostApp(host, framework.WithDB(db), framework.WithConfig(framework.AppConfig{Name: "relayboard"}))

	mgr := auth.New(auth.AuthConfig{
		DevMode:      true,
		UserStore:    auth.NewEntityUserStore(db, "auth_users"),
		SessionStore: auth.NewEntitySessionStore(db, "auth_sessions"),
	})
	mgr.Use(auth.NewCorePlugin())
	if err := mgr.Init(nil); err != nil {
		return nil, nil, err
	}
	mgr.RegisterRoutes(fw.Router())
	fw.Use(auth.SessionMiddleware(mgr), flagContextMiddleware)

	rb := &relayboard{}
	if cfg.postHogKey != "" {
		ph := posthog.New(posthog.Config{Key: cfg.postHogKey, SelfHost: cfg.postHogHost})
		fw.RegisterPlugin(ph)
		if err := ph.Attach(host); err != nil {
			return nil, nil, err
		}
		fw.SetFlagStore(phFlagStore{host: cfg.postHogHost, key: cfg.postHogKey})
		rb.phMount = ph.Base()
	}
	gate.enabled = func(ctx context.Context) bool { return fw.IsEnabled(ctx, "beta-access") }

	fw.Router().Get("/__site/ab.js", uihost.ScriptHandler(abJS))
	if err := host.RegisterExternalScript(uihost.ScriptURL("/__site/ab.js", abJS)); err != nil {
		return nil, nil, err
	}
	if err := fw.InitPlugins(); err != nil {
		return nil, nil, err
	}
	return fw, rb, nil
}

func main() {
	cfg := configFromEnv()
	db, err := openDB(cfg.dbPath)
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	defer db.Close()
	fw, rb, err := newApp(db, cfg)
	if err != nil {
		log.Fatalf("newApp: %v", err)
	}
	if rb.phMount == "" {
		log.Printf("relayboard: POSTHOG_KEY unset; running without analytics (/beta stays invite-only)")
	} else {
		log.Printf("relayboard: posthog %s through %s", cfg.postHogHost, rb.phMount)
	}
	log.Printf("relayboard: serving on %s", cfg.addr)
	log.Fatal(fw.Start(cfg.addr))
}
