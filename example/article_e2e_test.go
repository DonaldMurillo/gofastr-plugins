package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/DonaldMurillo/gofastr-plugins/richtext"
	coreapp "github.com/DonaldMurillo/gofastr/core-ui/app"
	"github.com/DonaldMurillo/gofastr/core-ui/component"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/core/schema"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/contentui"
	"github.com/DonaldMurillo/gofastr/framework/entity"
	"github.com/DonaldMurillo/gofastr/framework/entityui"
	"github.com/DonaldMurillo/gofastr/framework/ui/theme"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
	_ "github.com/DonaldMurillo/gofastr/sqlite/stdlib"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

type articleScreen struct {
	component.ContextOnly
	id   string
	draw func(ctx context.Context, id string) render.HTML
}

func (s *articleScreen) SetParams(p map[string]string)            { s.id = p["id"] }
func (s *articleScreen) ScreenTitle(context.Context) string       { return "Posts" }
func (s *articleScreen) ScreenDescription(context.Context) string { return "" }
func (s *articleScreen) ScreenType() coreapp.ScreenType           { return coreapp.ScreenPage }
func (s *articleScreen) RenderCtx(ctx context.Context) render.HTML {
	return s.draw(ctx, s.id)
}

// startArticles serves an entity whose body is an article with a block of the
// app's own, edited in the forms entityui makes.
func startArticles(t *testing.T) (*httptest.Server, *sql.DB) {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "articles.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	site := coreapp.NewApp("articles").WithTheme(theme.Default())
	app := framework.NewUIHostApp(uihost.New(site, richtext.UIHostOption()), framework.WithDB(db), framework.WithAPIPrefix("/api"))
	editor := richtext.New(richtext.WithDevGrantAll())
	app.RegisterPlugin(editor)
	body := editor.Field(contentui.New(contentui.Config{Blocks: []contentui.Block{{
		Name:   "product_card",
		Fields: []schema.Field{{Name: "sku", Type: schema.String, Required: true}, {Name: "gift", Type: schema.Bool, Required: true}},
		Render: func(c contentui.Context) (render.HTML, error) { return render.Text(c.String("sku")), nil },
	}}}))
	app.Entity("posts", entity.EntityConfig{
		Table: "posts", Exposure: &entity.ExposureConfig{Public: true},
		Fields:  []schema.Field{{Name: "title", Type: schema.String}, {Name: "body", Type: schema.JSON}},
		Display: &entity.DisplayConfig{Fields: map[string]entity.FieldDisplay{"body": {Input: "article"}}},
	})
	body.Attach(app, "posts", "body")
	screens := app.EntityUI(entityui.Extensions{Kinds: map[string]entityui.Kind{"article": body.Kind()}})
	if err := framework.AutoMigrate(db, app.Registry); err != nil {
		t.Fatal(err)
	}
	site.Register("/posts", &articleScreen{draw: func(ctx context.Context, _ string) render.HTML {
		return screens.List("posts").Base("/posts").RenderCtx(ctx)
	}}, nil)
	site.Register("/posts/create", &articleScreen{draw: func(ctx context.Context, _ string) render.HTML {
		return screens.Create("posts").Base("/posts").RenderCtx(ctx)
	}}, nil)
	site.Register("/posts/{id}", &articleScreen{draw: func(ctx context.Context, id string) render.HTML {
		return screens.Record("posts", id).Base("/posts").RenderCtx(ctx)
	}}, nil)
	// Start mounts the site's screens; Router alone does not.
	if err := app.InitPlugins(); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(app.Router())
	t.Cleanup(srv.Close)
	return srv, db
}

// ctrlKey presses Ctrl and a letter. command is what the browser itself does
// for that shortcut, which a dispatched key needs spelled out.
func ctrlKey(ctx context.Context, t *testing.T, letter, command string) {
	t.Helper()
	up := string(letter[0] - 'a' + 'A')
	key := input.DispatchKeyEventParams{
		Type: input.DispatchKeyEventTypeRawKeyDown, Modifiers: 2, Key: letter, Code: "Key" + up,
		WindowsVirtualKeyCode: int64(up[0]), NativeVirtualKeyCode: int64(up[0]),
	}
	if command != "" {
		key.Commands = []string{command}
	}
	if _, err := chromedp.Call(ctx, input.DispatchKeyEvent, key); err != nil {
		t.Fatal(err)
	}
	key.Type, key.Commands = input.DispatchKeyEventTypeKeyUp, nil
	if _, err := chromedp.Call(ctx, input.DispatchKeyEvent, key); err != nil {
		t.Fatal(err)
	}
}

// TestArticleField writes, saves and edits an article through a generated form.
func TestArticleField(t *testing.T) {
	t.Parallel()
	srv, db := startArticles(t)
	ctx, cancel := newChrome(t)
	defer cancel()

	open := func(path string) {
		t.Helper()
		// The database has a save before the page has the answer to it, and until
		// then the browser asks whether to leave.
		if !pollTrue(ctx, `!document.querySelector('[data-hui-dirty]')`, 10*time.Second) {
			t.Fatalf("open %s: the page before it never got its save", path)
		}
		if err := chromedp.Do(ctx, chromedp.Navigate(srv.URL+path)); err != nil {
			t.Fatalf("open %s: %v", path, err)
		}
		if !pollTrue(ctx, `!!(document.querySelector('iframe') && document.querySelector('iframe').__richtextReady === true)`, 10*time.Second) {
			t.Fatalf("%s: the editor never got ready", path)
		}
		xy := editorClickXYFrac(ctx, t, 0.6)
		if err := chromedp.Do(ctx, chromedp.MouseClickXY(xy[0], xy[1]), chromedp.Sleep(150*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
	}
	typed := func(text string) {
		t.Helper()
		if err := chromedp.Do(ctx, chromedp.KeyEvent(text)); err != nil {
			t.Fatal(err)
		}
	}
	enter := func() {
		t.Helper()
		time.Sleep(200 * time.Millisecond) // a menu or a form opens
		if err := pressEnter(ctx); err != nil {
			t.Fatal(err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	// stored waits until the database holds the body want.
	stored := func(step, want string) (id string) {
		t.Helper()
		var wanted any
		if err := json.Unmarshal([]byte(want), &wanted); err != nil {
			t.Fatal(err)
		}
		var body string
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			var got any
			if db.QueryRow("SELECT id, body FROM posts").Scan(&id, &body) == nil &&
				json.Unmarshal([]byte(body), &got) == nil && reflect.DeepEqual(got, wanted) {
				return id
			}
		}
		t.Fatalf("%s: stored\n%s\nwant\n%s", step, body, want)
		return ""
	}

	article := func(blocks string) string { return `{"version":1,"blocks":[` + blocks + `]}` }
	line := func(text string) string {
		return fmt.Sprintf(`{"type":"paragraph","text":[{"text":%q}]}`, text)
	}
	// Nobody touches the box for "gift": a required one is saved as it shows.
	const card = `{"type":"product_card","props":{"sku":"mug-01","gift":false}}`

	open("/posts/create")
	typed("Hello")
	enter()
	typed("/product")
	enter() // opens the form for the card's sku
	typed("mug-01")
	enter()
	typed("Bye")
	// At once: the editor has not sent the page its last keystrokes yet.
	if _, err := chromedp.Run(ctx, chromedp.Evaluate[json.RawMessage](
		`document.querySelector('[data-richtext-label]').closest('form').requestSubmit(), true`)); err != nil {
		t.Fatal(err)
	}
	id := stored("submit right after typing", article(line("Hello")+","+card+","+line("Bye")))

	// Typing over a selected card leaves the card.
	open("/posts/" + id)
	ctrlKey(ctx, t, "a", "selectAll")
	typed("Short")
	enter()
	typed("/product")
	enter()
	typed("mug-01")
	enter()
	if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.ArrowUp)); err != nil {
		t.Fatal(err)
	}
	typed("Kept")
	ctrlKey(ctx, t, "s", "")
	stored("Ctrl+S in the editor", article(line("Short")+","+card+","+line("Kept")))

	// Blocks whose HTML looks like another block's or could leave something out.
	every := article(card + `,{"type":"list","props":{"style":"check"},"blocks":[{"type":"list_item","props":{"checked":true},"blocks":[` + line("done") + `]}]},` +
		`{"type":"code","props":{"language":"go","meta":"{1,3}"},"text":[{"text":"a := 1\n\nb"}]},` +
		`{"type":"callout","blocks":[` + line("no variant") + `]},` + line("end"))
	if _, err := db.Exec("UPDATE posts SET body = ?", every); err != nil {
		t.Fatal(err)
	}
	open("/posts/" + id)
	ctrlKey(ctx, t, "a", "selectAll")
	ctrlKey(ctx, t, "x", "cut")
	typed("cut")
	ctrlKey(ctx, t, "s", "")
	stored("cut", article(line("cut")))
	open("/posts/" + id)
	ctrlKey(ctx, t, "a", "selectAll")
	ctrlKey(ctx, t, "v", "paste")
	time.Sleep(200 * time.Millisecond)
	ctrlKey(ctx, t, "s", "")
	stored("paste", every)

	// Plain text pasted at the end of "ab", or over its last letter. It comes
	// from the title box, so the clipboard has no HTML.
	code := func(text string) string { return fmt.Sprintf(`{"type":"code","text":[{"text":%q}]}`, text) }
	const address = "https://example.com/a"
	for _, c := range []struct {
		clip, before string
		over         bool
		want         string
	}{
		{"# Big", "", false, line("ab") + `,{"type":"heading","props":{"level":1},"text":[{"text":"Big"}]}`},
		{address, "", true, `{"type":"paragraph","text":[{"text":"a"},{"text":"b","marks":[{"type":"link","props":{"href":"` + address + `"}}]}]}`},
		{"# Big", "```", false, code("ab# Big")},
		{address, "```", true, code("a" + address)},
	} {
		if _, err := db.Exec("UPDATE posts SET body = ?", article(line(""))); err != nil {
			t.Fatal(err)
		}
		open("/posts/" + id)
		if _, err := chromedp.Run(ctx, chromedp.Evaluate[json.RawMessage](`document.querySelector('input[name="title"]').select(), true`)); err != nil {
			t.Fatal(err)
		}
		typed(c.clip)
		ctrlKey(ctx, t, "a", "selectAll")
		ctrlKey(ctx, t, "c", "copy")
		xy := editorClickXYFrac(ctx, t, 0.6)
		if err := chromedp.Do(ctx, chromedp.MouseClickXY(xy[0], xy[1]), chromedp.Sleep(150*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		typed(c.before)
		typed("ab")
		if c.over {
			if err := chromedp.Do(ctx, chromedp.KeyEvent(kb.ArrowLeft, chromedp.KeyModifiers(chromedp.ModifierShift))); err != nil {
				t.Fatal(err)
			}
		}
		ctrlKey(ctx, t, "v", "paste")
		time.Sleep(200 * time.Millisecond)
		ctrlKey(ctx, t, "s", "")
		stored("paste "+c.clip+" after "+c.before+"ab", article(c.want))
	}
}
