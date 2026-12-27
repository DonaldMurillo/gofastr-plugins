package main

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/DonaldMurillo/gofastr-plugins/richtext"
	appui "github.com/DonaldMurillo/gofastr/core-ui/app"
	"github.com/DonaldMurillo/gofastr/core-ui/component"
	"github.com/DonaldMurillo/gofastr/core-ui/html"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/core/textsafe"
	"github.com/DonaldMurillo/gofastr/framework/headless"
	"github.com/DonaldMurillo/gofastr/framework/ui"
)

const (
	maxSmallForm = 64 << 10
	maxPostForm  = 4 << 20
)

type loginScreen struct {
	component.ContextOnly
	app *app
}

func (*loginScreen) ScreenTitle(context.Context) string { return "Sign in" }
func (*loginScreen) RenderCtx(ctx context.Context) render.HTML {
	q := appui.QueryFromContext(ctx)
	if isAdmin(ctx) {
		return ui.Stack(ui.StackConfig{Gap: ui.GapLG},
			ui.PageHeader(ui.PageHeaderConfig{Title: "Already signed in"}),
			ui.LinkButton(ui.LinkButtonConfig{Label: "Go to the admin", Href: "/admin"}))
	}
	var parts []render.HTML
	if q.Get("error") != "" {
		parts = append(parts, ui.Callout(ui.CalloutConfig{Title: "Wrong password", Variant: ui.StatusDanger}, render.Text("Try again.")))
	}
	form := ui.Form(ui.FormConfig{Action: "/admin/login/submit", Method: "POST", HideSubmit: true},
		html.Input(html.InputConfig{Type: "hidden", Name: "next", Value: q.Get("next")}),
		ui.FormField(ui.FormFieldConfig{
			Label: "Password", For: "admin-password", Required: true,
			Input: func(c headless.FieldControl) render.HTML {
				return ui.PasswordInput(ui.PasswordInputConfig{Field: c, Name: "password", Autocomplete: "current-password"})
			},
		}),
		ui.Button(ui.ButtonConfig{Label: "Sign in", Type: "submit", ID: "sign-in"}),
	)
	return ui.Stack(ui.StackConfig{Gap: ui.GapLG}, append(parts,
		ui.PageHeader(ui.PageHeaderConfig{Title: "Sign in", Subtitle: "The admin is where posts are written. Readers never need it."}),
		form,
		ui.Callout(ui.CalloutConfig{Title: "This is a demo credential", Variant: ui.StatusInfo},
			render.Text("The password is “demo” unless BLOG_ADMIN_PASSWORD says otherwise. A real app replaces session.go with battery/auth — accounts, reset, 2FA, the lot.")),
	)...)
}

func parseForm(w http.ResponseWriter, r *http.Request, limit int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	if err := r.ParseForm(); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "form too large", http.StatusRequestEntityTooLarge)
		} else {
			http.Error(w, "bad form", http.StatusBadRequest)
		}
		return false
	}
	return true
}

func (a *app) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !parseForm(w, r, maxSmallForm) {
		return
	}
	if !checkPassword(r.PostFormValue("password")) {
		http.Redirect(w, r, "/admin/login?error=1", http.StatusSeeOther)
		return
	}
	setSessionCookie(w, r, a.sessions.create())
	next := textsafe.SanitizeControlBytes(r.PostFormValue("next"))
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") {
		next = "/admin"
	}
	http.Redirect(w, r, next, http.StatusSeeOther)
}

func (a *app) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		a.sessions.destroy(c.Value)
	}
	clearSessionCookie(w)
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

type adminListScreen struct {
	component.ContextOnly
	app *app
}

func (*adminListScreen) ScreenTitle(context.Context) string { return "Admin" }
func (s *adminListScreen) RenderCtx(context.Context) render.HTML {
	posts, err := s.app.store.All()
	if err != nil {
		return errorPanel(err)
	}
	header := ui.PageHeader(ui.PageHeaderConfig{
		Title: "Posts", Subtitle: "Drafts are visible here and nowhere else.",
		Actions: ui.Cluster(ui.ClusterConfig{Gap: ui.GapSM},
			ui.Form(ui.FormConfig{Action: "/admin/posts/new", Method: "POST", HideSubmit: true},
				ui.Button(ui.ButtonConfig{Label: "New post", Type: "submit"})),
			ui.LinkButton(ui.LinkButtonConfig{Label: "Sign out", Href: "/admin/logout", Variant: ui.ButtonGhost}),
		),
	})
	if len(posts) == 0 {
		return ui.Stack(ui.StackConfig{Gap: ui.GapLG}, header,
			ui.EmptyState(ui.EmptyStateConfig{Title: "No posts yet", Description: "Create one and the editor opens on it.", HeadingLevel: 2}))
	}
	rows := make([]render.HTML, 0, len(posts))
	for _, p := range posts {
		title := p.Title
		if strings.TrimSpace(title) == "" {
			title = "(untitled)"
		}
		publishLabel, publishTo := "Publish", StatusPublished
		if p.Published() {
			publishLabel, publishTo = "Unpublish", StatusDraft
		}
		rows = append(rows, ui.Card(ui.CardConfig{
			Header: ui.Cluster(ui.ClusterConfig{Gap: ui.GapSM, Align: ui.AlignCenter, Justify: ui.JustifyBetween},
				html.Link(html.LinkConfig{Href: "/admin/posts/" + p.ID, Text: title}), statusBadge(p)),
			Footer: ui.Cluster(ui.ClusterConfig{Gap: ui.GapSM, Align: ui.AlignCenter},
				ui.Muted(render.Text("Updated "+p.UpdatedAt.Format("2 Jan 2006 15:04"))),
				ui.LinkButton(ui.LinkButtonConfig{Label: "Edit", Href: "/admin/posts/" + p.ID, Variant: ui.ButtonSecondary, Size: ui.ButtonSizeSmall}),
				ui.Form(ui.FormConfig{Action: "/admin/posts/" + p.ID + "/status", Method: "POST", HideSubmit: true},
					html.Input(html.InputConfig{Type: "hidden", Name: "status", Value: publishTo}),
					ui.Button(ui.ButtonConfig{Label: publishLabel, Type: "submit", Variant: ui.ButtonSecondary, Size: ui.ButtonSizeSmall})),
				ui.Form(ui.FormConfig{Action: "/admin/posts/" + p.ID + "/delete", Method: "POST", HideSubmit: true},
					ui.Button(ui.ButtonConfig{Label: "Delete", Type: "submit", Variant: ui.ButtonGhost, Size: ui.ButtonSizeSmall})),
			),
		}, ui.Muted(render.Text(p.Summary))))
	}
	return ui.Stack(ui.StackConfig{Gap: ui.GapLG}, header, ui.Stack(ui.StackConfig{Gap: ui.GapMD}, rows...))
}

type editScreen struct {
	component.ContextOnly
	app *app
	id  string
}

func (s *editScreen) SetParams(params map[string]string) { s.id = params["id"] }
func (s *editScreen) ScreenTitle(context.Context) string {
	if p, err := s.app.store.ByID(s.id); err == nil && p.Title != "" {
		return "Editing " + p.Title
	}
	return "Edit post"
}
func (s *editScreen) RenderCtx(ctx context.Context) render.HTML {
	p, err := s.app.store.ByID(s.id)
	if err != nil {
		return ui.EmptyState(ui.EmptyStateConfig{
			Title: "That post is gone", Description: "It may have been deleted from another tab.", HeadingLevel: 1,
			Action: ui.LinkButton(ui.LinkButtonConfig{Label: "Back to the admin", Href: "/admin"}),
		})
	}
	form := ui.Form(ui.FormConfig{Action: "/admin/posts/" + p.ID, Method: "POST", HideSubmit: true},
		ui.TextField(ui.TextFieldConfig{Label: "Title", Name: "title", ID: "post-title", Value: p.Title, Required: true}),
		ui.TextField(ui.TextFieldConfig{Label: "Slug", Name: "slug", ID: "post-slug", Value: p.Slug, Help: slugHelp(p)}),
		ui.TextArea(ui.TextAreaConfig{Label: "Summary", Name: "summary", ID: "post-summary", Value: p.Summary, Rows: 2, Help: "Shown on cards and in the feed."}),
		ui.TextField(ui.TextFieldConfig{Label: "Tags", Name: "tags", ID: "post-tags", Value: joinTags(p.Tags), Help: "Comma separated."}),
		ui.Select(ui.SelectConfig{Label: "Status", Name: "status", ID: "post-status", Options: []ui.SelectOption{
			{Value: StatusDraft, Text: "Draft", Selected: !p.Published()},
			{Value: StatusPublished, Text: "Published", Selected: p.Published()},
		}}),
		richtext.Mount(richtext.MountConfig{DocID: p.ID, JSONField: "body_json", MDField: "body_md", MinHeight: "420px", Doc: p.BodyJSON}),
		ui.Cluster(ui.ClusterConfig{Gap: ui.GapSM},
			ui.Button(ui.ButtonConfig{Label: "Save", Type: "submit", ID: "save-post"}),
			ui.LinkButton(ui.LinkButtonConfig{Label: "Back", Href: "/admin", Variant: ui.ButtonGhost}),
		),
	)
	head := []render.HTML{ui.PageHeader(ui.PageHeaderConfig{Title: "Edit post", Eyebrow: "Admin", Actions: statusBadge(p)})}
	if p.Published() {
		head = append(head, ui.LinkButton(ui.LinkButtonConfig{Label: "View published post", Href: "/posts/" + p.Slug, Variant: ui.ButtonSecondary}))
	}
	return ui.Stack(ui.StackConfig{Gap: ui.GapLG}, append(head,
		ui.Callout(ui.CalloutConfig{Title: "The editor autosaves", Variant: ui.StatusInfo},
			render.Text("Body changes save over the plugin bridge as you type. Save writes the fields above — title, slug, summary, tags, status.")),
		form)...)
}

func stripSlugSuffix(slug string) string {
	i := strings.LastIndexByte(slug, '-')
	if i <= 0 || i == len(slug)-1 {
		return slug
	}
	for _, r := range slug[i+1:] {
		if r < '0' || r > '9' {
			return slug
		}
	}
	return slug[:i]
}

func slugHelp(p *Post) string {
	if p.Published() {
		return "Frozen: this post is published, so its URL stays put unless you change it here."
	}
	return "Follows the title while this is a draft. Type one to fix it in place."
}

func (a *app) handleNewPost(w http.ResponseWriter, r *http.Request) {
	p, err := a.store.Create(&Post{Title: "Untitled post", Status: StatusDraft})
	if err != nil {
		serverError(w, err)
		return
	}
	http.Redirect(w, r, "/admin/posts/"+p.ID, http.StatusSeeOther)
}

func (a *app) handleSavePost(w http.ResponseWriter, r *http.Request) {
	p, err := a.store.ByID(r.PathValue("id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if !parseForm(w, r, maxPostForm) {
		return
	}
	title, summary, submittedSlug, rawTags := strings.TrimSpace(r.PostFormValue("title")), strings.TrimSpace(r.PostFormValue("summary")), strings.TrimSpace(r.PostFormValue("slug")), r.PostFormValue("tags")
	if !textsafe.Storable(title) || !textsafe.Storable(summary) || !textsafe.Storable(submittedSlug) || !textsafe.Storable(rawTags) {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	wasPublished, autoSlug := p.Published(), stripSlugSuffix(p.Slug) == TagSlug(p.Title)
	p.Title, p.Summary = title, summary
	switch {
	case submittedSlug != "" && submittedSlug != p.Slug:
		p.Slug = submittedSlug
	case !wasPublished && autoSlug:
		p.Slug = ""
	}
	p.Tags = splitTags(rawTags)
	if status := r.PostFormValue("status"); status == StatusDraft || status == StatusPublished {
		p.Status = status
	}
	if p.Status == StatusPublished && p.PublishedAt.IsZero() {
		p.PublishedAt = p.UpdatedAt
	}
	if p.Title == "" {
		p.Title = "Untitled post"
	}
	if err := a.store.Update(p); err != nil {
		serverError(w, err)
		return
	}
	if bodyJSON := r.PostFormValue("body_json"); strings.TrimSpace(bodyJSON) != "" {
		if err := a.store.UpdateBody(p.ID, bodyJSON, r.PostFormValue("body_md")); err != nil {
			serverError(w, err)
			return
		}
	}
	http.Redirect(w, r, "/admin/posts/"+p.ID, http.StatusSeeOther)
}

func (a *app) handleSetStatus(w http.ResponseWriter, r *http.Request) {
	if !parseForm(w, r, maxSmallForm) {
		return
	}
	status := r.PostFormValue("status")
	if status != StatusDraft && status != StatusPublished {
		http.Error(w, "unknown status", http.StatusBadRequest)
		return
	}
	if err := a.store.SetStatus(r.PathValue("id"), status); err != nil {
		serverError(w, err)
		return
	}
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}

func (a *app) handleDeletePost(w http.ResponseWriter, r *http.Request) {
	if err := a.store.Delete(r.PathValue("id")); err != nil {
		serverError(w, err)
		return
	}
	http.Redirect(w, r, "/admin", http.StatusSeeOther)
}

func (a *app) registerAdminScreens(uiApp *appui.App, layout *appui.Layout) {
	uiApp.Register("/admin/login", &loginScreen{app: a}, layout)
	uiApp.Register("/admin", &adminListScreen{app: a}, layout)
	uiApp.Register("/admin/posts/:id", &editScreen{app: a}, layout)
}
