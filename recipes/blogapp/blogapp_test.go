package main

import (
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"testing"

	_ "github.com/DonaldMurillo/gofastr/sqlite/stdlib"
)

func testApp(t *testing.T) (*httptest.Server, *app) {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	fw, a, err := newApp(db)
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}
	srv := httptest.NewServer(fw.Router())
	t.Cleanup(srv.Close)
	return srv, a
}

func client(t *testing.T) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func get(t *testing.T, c *http.Client, target string) (int, string, string) {
	t.Helper()
	resp, err := c.Get(target)
	if err != nil {
		t.Fatalf("GET %s: %v", target, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body), resp.Header.Get("Location")
}

func post(t *testing.T, c *http.Client, target string, form url.Values) (int, string) {
	t.Helper()
	resp, err := c.PostForm(target, form)
	if err != nil {
		t.Fatalf("POST %s: %v", target, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode, resp.Header.Get("Location")
}

func login(t *testing.T, c *http.Client, base string) {
	t.Helper()
	if status, loc := post(t, c, base+"/admin/login/submit", url.Values{"password": {"demo"}}); status != http.StatusSeeOther || loc != "/admin" {
		t.Fatalf("login = %d -> %q, want 303 -> /admin", status, loc)
	}
}

func TestPublicRoutesRender(t *testing.T) {
	srv, _ := testApp(t)
	c := client(t)
	for _, path := range []string{"/", "/tags", "/archive", "/search", "/search?q=editor", "/feed.xml", "/sitemap.xml", "/robots.txt", "/admin/login"} {
		t.Run(path, func(t *testing.T) {
			if status, body, _ := get(t, c, srv.URL+path); status != http.StatusOK || strings.TrimSpace(body) == "" {
				t.Fatalf("GET %s = %d (empty=%v)", path, status, strings.TrimSpace(body) == "")
			}
		})
	}
}

func TestSeededPostRenders(t *testing.T) {
	srv, a := testApp(t)
	c := client(t)
	posts, err := a.store.Published()
	if err != nil || len(posts) == 0 {
		t.Fatalf("published = %d, err=%v", len(posts), err)
	}
	for _, p := range posts {
		if status, body, _ := get(t, c, srv.URL+"/posts/"+p.Slug); status != http.StatusOK || !strings.Contains(body, p.Title) {
			t.Errorf("%s: status=%d hasTitle=%v", p.Slug, status, strings.Contains(body, p.Title))
		}
	}
}

func TestReaderNeverGetsTheEditor(t *testing.T) {
	srv, a := testApp(t)
	const slug = "why-the-reader-never-loads-the-editor"
	if _, err := a.store.BySlug(slug); err != nil {
		t.Fatalf("fixture post %s missing: %v", slug, err)
	}
	_, body, _ := get(t, client(t), srv.URL+"/posts/"+slug)
	for _, banned := range []string{"data-fui-plugin", "richtext/plugin.js", "/__gofastr/plugin/richtext/frame"} {
		if strings.Contains(body, banned) {
			t.Errorf("public post contains %q", banned)
		}
	}
	for _, want := range []string{"canonical ProseMirror document", "richtext-read"} {
		if !strings.Contains(body, want) {
			t.Errorf("public post missing %q", want)
		}
	}
}

func TestDraftsAreInvisible(t *testing.T) {
	srv, a := testApp(t)
	c := client(t)
	all, _ := a.store.All()
	var draft *Post
	for _, p := range all {
		if !p.Published() {
			draft = p
		}
	}
	if draft == nil {
		t.Fatal("seed has no draft")
	}
	if status, _, _ := get(t, c, srv.URL+"/posts/"+draft.Slug); status != http.StatusNotFound {
		t.Errorf("draft status = %d, want 404", status)
	}
	for _, path := range []string{"/", "/archive", "/feed.xml", "/sitemap.xml"} {
		if _, body, _ := get(t, c, srv.URL+path); strings.Contains(body, draft.Slug) {
			t.Errorf("%s leaks draft slug %q", path, draft.Slug)
		}
	}
}

func TestPaginationInRangeStaysOK(t *testing.T) {
	srv, a := testApp(t)
	c := client(t)
	published, err := a.store.Published()
	if err != nil {
		t.Fatal(err)
	}
	for i := len(published); i < postsPerPage+1; i++ {
		p, err := a.store.Create(&Post{Title: fmt.Sprintf("Filler %d", i), Status: StatusPublished})
		if err != nil {
			t.Fatal(err)
		}
		if err := a.store.SetStatus(p.ID, StatusPublished); err != nil {
			t.Fatal(err)
		}
	}
	for path, want := range map[string]int{"/": http.StatusOK, "/page/2": http.StatusOK, "/page/3": http.StatusNotFound} {
		if status, _, _ := get(t, c, srv.URL+path); status != want {
			t.Errorf("%s status = %d, want %d", path, status, want)
		}
	}
}

func TestUnknownPathsGetHardNotFound(t *testing.T) {
	srv, _ := testApp(t)
	c := client(t)
	for _, path := range []string{"/posts/no-such-post", "/tags/no-such-tag", "/page/1", "/page/99", "/404", "/nothing-here"} {
		t.Run(path, func(t *testing.T) {
			status, body, _ := get(t, c, srv.URL+path)
			if status != http.StatusNotFound || !strings.Contains(body, "404") || !strings.Contains(body, "Back to posts") {
				t.Fatalf("%s: status=%d has404=%v hasLink=%v", path, status, strings.Contains(body, "404"), strings.Contains(body, "Back to posts"))
			}
		})
	}
}

func TestAdminRequiresLogin(t *testing.T) {
	srv, a := testApp(t)
	c := client(t)
	all, _ := a.store.All()
	id := all[0].ID

	t.Run("GET redirects", func(t *testing.T) {
		for _, path := range []string{"/admin", "/admin/posts/" + id} {
			if status, _, loc := get(t, c, srv.URL+path); status != http.StatusSeeOther || !strings.HasPrefix(loc, "/admin/login") {
				t.Errorf("%s = %d -> %q, want 303 -> /admin/login*", path, status, loc)
			}
		}
	})
	t.Run("writes are refused", func(t *testing.T) {
		for _, path := range []string{"/admin/posts/new", "/admin/posts/" + id, "/admin/posts/" + id + "/status", "/admin/posts/" + id + "/delete"} {
			if status, _ := post(t, c, srv.URL+path, url.Values{}); status != http.StatusForbidden {
				t.Errorf("%s = %d, want 403", path, status)
			}
		}
		if after, _ := a.store.All(); len(after) != len(all) {
			t.Errorf("post count changed from %d to %d", len(all), len(after))
		}
	})
}

func TestWrongPasswordDoesNotSignIn(t *testing.T) {
	srv, _ := testApp(t)
	c := client(t)
	if status, loc := post(t, c, srv.URL+"/admin/login/submit", url.Values{"password": {"wrong"}}); status != http.StatusSeeOther || !strings.Contains(loc, "error=1") {
		t.Fatalf("wrong login = %d -> %q", status, loc)
	}
	if status, _, _ := get(t, c, srv.URL+"/admin"); status != http.StatusSeeOther {
		t.Errorf("/admin status = %d after failed login, want 303", status)
	}
}

func TestLoginNextIsNotAnOpenRedirect(t *testing.T) {
	srv, _ := testApp(t)
	for _, tc := range []struct{ next, want string }{
		{"https://evil.example/", "/admin"},
		{"//evil.example/", "/admin"},
		{"http://evil.example", "/admin"},
		{"/admin/posts", "/admin/posts"},
	} {
		if _, loc := post(t, client(t), srv.URL+"/admin/login/submit", url.Values{"password": {"demo"}, "next": {tc.next}}); loc != tc.want {
			t.Errorf("next=%q -> %q, want %q", tc.next, loc, tc.want)
		}
	}
}

func TestAdminListShowsDraftsAfterLogin(t *testing.T) {
	srv, a := testApp(t)
	c := client(t)
	login(t, c, srv.URL)
	status, body, _ := get(t, c, srv.URL+"/admin")
	if status != http.StatusOK || !strings.Contains(body, "Draft") {
		t.Fatalf("admin list status=%d hasDraft=%v", status, strings.Contains(body, "Draft"))
	}
	all, _ := a.store.All()
	for _, p := range all {
		if !strings.Contains(body, p.ID) {
			t.Errorf("missing post %s", p.ID)
		}
	}
}

func TestCreateEditPublishDelete(t *testing.T) {
	srv, a := testApp(t)
	c := client(t)
	login(t, c, srv.URL)

	_, loc := post(t, c, srv.URL+"/admin/posts/new", url.Values{})
	if !strings.HasPrefix(loc, "/admin/posts/") {
		t.Fatalf("new post -> %q", loc)
	}
	id := strings.TrimPrefix(loc, "/admin/posts/")

	status, editPage, _ := get(t, c, srv.URL+"/admin/posts/"+id)
	if status != http.StatusOK || !strings.Contains(editPage, "data-fui-plugin") || !strings.Contains(editPage, `name="body_json"`) || !strings.Contains(editPage, `name="body_md"`) {
		t.Fatalf("edit page invalid: status=%d", status)
	}

	body := `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"Hello from the test."}]}]}`
	if _, loc = post(t, c, srv.URL+"/admin/posts/"+id, url.Values{
		"title": {"A test post"}, "summary": {"Written by the test suite."}, "tags": {"testing, go"},
		"status": {StatusDraft}, "body_json": {body}, "body_md": {"Hello from the test."},
	}); loc != "/admin/posts/"+id {
		t.Fatalf("save -> %q", loc)
	}
	saved, err := a.store.ByID(id)
	if err != nil || saved.Title != "A test post" || saved.Slug != "a-test-post" || len(saved.Tags) != 2 || saved.Published() {
		t.Fatalf("saved mismatch: %+v err=%v", saved, err)
	}
	if status, _, _ := get(t, c, srv.URL+"/posts/"+saved.Slug); status != http.StatusNotFound {
		t.Errorf("draft readable: %d", status)
	}

	post(t, c, srv.URL+"/admin/posts/"+id+"/status", url.Values{"status": {StatusPublished}})
	published, _ := a.store.ByID(id)
	if !published.Published() || published.PublishedAt.IsZero() {
		t.Fatalf("publish failed: %+v", published)
	}
	if status, page, _ := get(t, c, srv.URL+"/posts/"+published.Slug); status != http.StatusOK || !strings.Contains(page, "Hello from the test.") {
		t.Fatalf("published post: status=%d", status)
	}
	for _, path := range []string{"/", "/feed.xml"} {
		if _, out, _ := get(t, c, srv.URL+path); !strings.Contains(out, "A test post") {
			t.Errorf("published post missing from %s", path)
		}
	}

	post(t, c, srv.URL+"/admin/posts/"+id+"/status", url.Values{"status": {StatusDraft}})
	if u, _ := a.store.ByID(id); u.Published() {
		t.Fatal("unpublish did not take")
	}
	if _, home, _ := get(t, c, srv.URL+"/"); strings.Contains(home, "A test post") {
		t.Error("unpublished post still on homepage")
	}

	post(t, c, srv.URL+"/admin/posts/"+id+"/delete", url.Values{})
	if _, err := a.store.ByID(id); err == nil {
		t.Error("post survived delete")
	}
	if status, _, _ := get(t, c, srv.URL+"/posts/"+published.Slug); status != http.StatusNotFound {
		t.Errorf("deleted post still readable: %d", status)
	}
}

func TestSlugFollowsTitleUntilPublished(t *testing.T) {
	srv, a := testApp(t)
	c := client(t)
	login(t, c, srv.URL)
	_, loc := post(t, c, srv.URL+"/admin/posts/new", url.Values{})
	id := strings.TrimPrefix(loc, "/admin/posts/")

	slug := "untitled-post"
	for _, step := range []struct{ title, submitSlug, status, want string }{
		{"First title", slug, StatusDraft, "first-title"},
		{"Second title", "", StatusDraft, "second-title"},
		{"Third title", "my-own-slug", StatusDraft, "my-own-slug"},
		{"Published title", "", StatusPublished, "my-own-slug"},
		{"Renamed after publishing", "", StatusPublished, "my-own-slug"},
		{"Renamed after publishing", "deliberate-move", StatusPublished, "deliberate-move"},
	} {
		sub := step.submitSlug
		if sub == "" {
			sub = slug
		}
		post(t, c, srv.URL+"/admin/posts/"+id, url.Values{"title": {step.title}, "slug": {sub}, "status": {step.status}})
		p, err := a.store.ByID(id)
		if err != nil {
			t.Fatal(err)
		}
		if p.Slug != step.want {
			t.Fatalf("title=%q submit=%q status=%q: slug=%q, want %q", step.title, sub, step.status, p.Slug, step.want)
		}
		slug = p.Slug
	}
}

func TestSlugCollisionsGetASuffix(t *testing.T) {
	srv, a := testApp(t)
	c := client(t)
	login(t, c, srv.URL)
	seen := map[string]bool{}
	var slugs []string
	for range 3 {
		_, loc := post(t, c, srv.URL+"/admin/posts/new", url.Values{})
		id := strings.TrimPrefix(loc, "/admin/posts/")
		post(t, c, srv.URL+"/admin/posts/"+id, url.Values{"title": {"Same title"}, "slug": {""}, "status": {StatusDraft}})
		p, err := a.store.ByID(id)
		if err != nil {
			t.Fatal(err)
		}
		if p.Slug == "" || seen[p.Slug] {
			t.Fatalf("bad/duplicate slug %q in %v", p.Slug, slugs)
		}
		seen[p.Slug] = true
		slugs = append(slugs, p.Slug)
	}
	if slugs[0] != "same-title" {
		t.Errorf("first slug = %q, want same-title", slugs[0])
	}
}

func pluginSavePayload(docID, text string) string {
	return fmt.Sprintf(`{"docId":%q,"doc":{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":%q}]}]},"markdown":%q,"schemaVersion":"richtext-v1"}`, docID, text, text)
}

func TestAnonymousPluginSaveCannotOverwriteAPost(t *testing.T) {
	srv, a := testApp(t)
	posts, _ := a.store.Published()
	target := posts[0]
	before, err := a.store.ByID(target.ID)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client(t).Post(srv.URL+"/__gofastr/plugin/richtext/save", "application/json", strings.NewReader(pluginSavePayload(target.ID, "OWNED")))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Error("plugin accepted anonymous save")
	}
	if after, _ := a.store.ByID(target.ID); after.BodyJSON != before.BodyJSON || strings.Contains(after.BodyJSON, "OWNED") {
		t.Fatal("anonymous save mutated database")
	}
	if _, page, _ := get(t, client(t), srv.URL+"/posts/"+target.Slug); strings.Contains(page, "OWNED") {
		t.Fatal("anonymous payload reached readers")
	}
}

func TestAuthenticatedPluginSaveWritesTheBody(t *testing.T) {
	srv, a := testApp(t)
	c := client(t)
	login(t, c, srv.URL)
	posts, _ := a.store.Published()
	target := posts[0]

	resp, err := c.Post(srv.URL+"/__gofastr/plugin/richtext/save", "application/json", strings.NewReader(pluginSavePayload(target.ID, "Autosaved.")))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("authenticated save = %d: %s", resp.StatusCode, body)
	}
	if after, _ := a.store.ByID(target.ID); !strings.Contains(after.BodyJSON, "Autosaved.") || after.BodyMD != "Autosaved." {
		t.Errorf("autosave mismatch: json=%q md=%q", after.BodyJSON, after.BodyMD)
	}
}

func TestAnonymousUploadIsRefused(t *testing.T) {
	srv, a := testApp(t)
	png := []byte{
		0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R',
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01, 0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89,
	}
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/__gofastr/plugin/richtext/upload", strings.NewReader(string(png)))
	req.Header.Set("Content-Type", "image/png")
	req.Header.Set("X-Upload-Name", "x.png")
	req.Header.Set("X-Upload-Type", "image/png")
	resp, err := client(t).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Error("plugin accepted anonymous upload")
	}
	if _, err := a.store.Image("anything"); err == nil {
		t.Error("image was stored")
	}
}

func TestFeedAndSitemap(t *testing.T) {
	srv, a := testApp(t)
	c := client(t)
	posts, _ := a.store.Published()
	_, feed, _ := get(t, c, srv.URL+"/feed.xml")
	_, sitemap, _ := get(t, c, srv.URL+"/sitemap.xml")
	for _, p := range posts {
		if !strings.Contains(feed, "/posts/"+p.Slug) || !strings.Contains(sitemap, "/posts/"+p.Slug) {
			t.Errorf("feed/sitemap missing %s", p.Slug)
		}
	}
	if !strings.Contains(feed, `rel="self"`) || !strings.Contains(feed, srv.URL+"/posts/") {
		t.Error("feed missing self link or absolute URL")
	}
	if strings.Contains(sitemap, "/admin") {
		t.Error("sitemap lists /admin")
	}
	if _, robots, _ := get(t, c, srv.URL+"/robots.txt"); !strings.Contains(robots, "Disallow: /admin") {
		t.Error("robots.txt missing Disallow: /admin")
	}
}

var idAttrRe = regexp.MustCompile(`\sid="([^"]+)"`)

func TestNoDuplicateElementIDs(t *testing.T) {
	srv, a := testApp(t)
	c := client(t)
	login(t, c, srv.URL)
	paths := []string{"/", "/tags", "/archive", "/search", "/search?q=editor", "/admin", "/admin/login"}
	posts, _ := a.store.Published()
	for _, p := range posts {
		paths = append(paths, "/posts/"+p.Slug)
	}
	all, _ := a.store.All()
	paths = append(paths, "/admin/posts/"+all[0].ID)

	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			status, body, _ := get(t, c, srv.URL+path)
			if status != http.StatusOK {
				t.Fatalf("status = %d", status)
			}
			seen := map[string]int{}
			for _, m := range idAttrRe.FindAllStringSubmatch(body, -1) {
				seen[m[1]]++
			}
			var dupes []string
			for id, n := range seen {
				if n > 1 {
					dupes = append(dupes, fmt.Sprintf("%s (%d×)", id, n))
				}
			}
			sort.Strings(dupes)
			if len(dupes) > 0 {
				t.Errorf("duplicate element ids: %v", dupes)
			}
		})
	}
}

func TestSecondNewPostSlugStillFollowsItsTitle(t *testing.T) {
	srv, a := testApp(t)
	c := client(t)
	login(t, c, srv.URL)
	var ids [2]string
	for i := range ids {
		_, loc := post(t, c, srv.URL+"/admin/posts/new", url.Values{})
		ids[i] = strings.TrimPrefix(loc, "/admin/posts/")
	}
	second, err := a.store.ByID(ids[1])
	if err != nil || second.Slug != "untitled-post-2" {
		t.Fatalf("second slug = %q, err=%v, want untitled-post-2", second.Slug, err)
	}
	post(t, c, srv.URL+"/admin/posts/"+ids[1], url.Values{"title": {"A real title"}, "slug": {second.Slug}, "status": {StatusDraft}})
	if after, _ := a.store.ByID(ids[1]); after.Slug != "a-real-title" {
		t.Errorf("slug = %q, want a-real-title", after.Slug)
	}
}

func TestStripSlugSuffix(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"untitled-post-2", "untitled-post"}, {"untitled-post-12", "untitled-post"},
		{"untitled-post", "untitled-post"}, {"post", "post"}, {"my-own-slug", "my-own-slug"},
		{"trailing-", "trailing-"}, {"-2", "-2"}, {"", ""},
	} {
		if got := stripSlugSuffix(tc.in); got != tc.want {
			t.Errorf("stripSlugSuffix(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
