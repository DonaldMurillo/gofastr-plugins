package main

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

var loadClock = time.Date(2026, 7, 28, 0, 0, 0, 0, time.UTC)

func loadTestSite(t *testing.T) *Site {
	t.Helper()
	sub, err := fs.Sub(contentFS, "content")
	if err != nil {
		t.Fatalf("fs.Sub: %v", err)
	}
	site, err := Load(sub, loadClock)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return site
}

func startServer(t *testing.T) (*httptest.Server, *Site) {
	t.Helper()
	app, site, err := newApp(loadClock)
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}
	srv := httptest.NewServer(app.Router())
	t.Cleanup(srv.Close)
	return srv, site
}

func get(t *testing.T, srv *httptest.Server, path string) (int, string, http.Header) {
	t.Helper()
	resp, err := srv.Client().Get(srv.URL + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	return resp.StatusCode, string(body), resp.Header
}

func TestEveryPublicRouteRenders(t *testing.T) {
	srv, site := startServer(t)
	paths := []string{"/", "/tags", "/archive", "/search", "/search?q=markdown", "/feed.xml", "/feed.json", "/sitemap.xml", "/robots.txt"}
	for _, p := range site.Posts {
		paths = append(paths, "/posts/"+p.Slug)
	}
	for _, tag := range site.Tags {
		paths = append(paths, "/tags/"+tag.Slug)
	}
	for _, page := range site.Pages {
		paths = append(paths, "/"+page.Slug)
	}
	if len(site.Posts) > postsPerPage {
		paths = append(paths, "/page/2")
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			if status, body, _ := get(t, srv, path); status != http.StatusOK || strings.TrimSpace(body) == "" {
				t.Fatalf("GET %s = %d (empty=%v)", path, status, strings.TrimSpace(body) == "")
			}
		})
	}
}

func TestPostPageRendersTitleBodyAndNavigation(t *testing.T) {
	srv, site := startServer(t)
	post, ok := site.PostBySlug("frontmatter-reference")
	if !ok {
		t.Fatal("fixture post missing")
	}
	status, body, _ := get(t, srv, "/posts/"+post.Slug)
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	for _, want := range []string{post.Title, "Frontmatter is the", "<table", "/tags/" + TagSlug("markdown")} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if post.Prev != nil && !strings.Contains(body, "/posts/"+post.Prev.Slug) {
		t.Errorf("missing prev link %s", post.Prev.Slug)
	}
	if post.Next != nil && !strings.Contains(body, "/posts/"+post.Next.Slug) {
		t.Errorf("missing next link %s", post.Next.Slug)
	}
}

func TestCodeBlocksAreRendered(t *testing.T) {
	srv, _ := startServer(t)
	_, body, _ := get(t, srv, "/posts/one-binary-no-assets")
	if strings.Contains(body, "```go") || !strings.Contains(body, "<pre") || !strings.Contains(body, "go:embed content") {
		t.Error("code block rendering failed")
	}
}

func TestSourceHTMLIsEscaped(t *testing.T) {
	srv, _ := startServer(t)
	if _, body, _ := get(t, srv, "/posts/markdown-subset"); !strings.Contains(body, "&lt;div&gt;") {
		t.Error("literal <div> was not escaped")
	}
}

func TestUnknownPathsReturn404(t *testing.T) {
	srv, _ := startServer(t)
	for _, path := range []string{"/posts/does-not-exist", "/posts/tags-are-just-strings", "/posts/scheduled-for-later", "/tags/not-a-tag", "/page/99", "/nope"} {
		t.Run(path, func(t *testing.T) {
			status, body, _ := get(t, srv, path)
			if status != http.StatusNotFound || !strings.Contains(body, "404") || !strings.Contains(body, "Back to posts") {
				t.Fatalf("%s = %d", path, status)
			}
		})
	}
}

func TestSearchPage(t *testing.T) {
	srv, _ := startServer(t)
	for _, tc := range []struct {
		name, path, sub string
		want            bool
	}{
		{"hit", "/search?q=frontmatter", "Frontmatter reference", true},
		{"miss", "/search?q=zzzznotarealword", "No matches", true},
		{"blank", "/search", "Type a query", true},
		{"drafts stay out", "/search?q=Tags+are+just+strings", "/posts/tags-are-just-strings", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if status, body, _ := get(t, srv, tc.path); status != http.StatusOK || strings.Contains(body, tc.sub) != tc.want {
				t.Errorf("%s: status=%d contains(%q)=%v want %v", tc.name, status, tc.sub, !tc.want, tc.want)
			}
		})
	}
}

func TestRSSFeed(t *testing.T) {
	srv, site := startServer(t)
	_, raw, hdr := get(t, srv, "/feed.xml")
	if ct := hdr.Get("Content-Type"); !strings.HasPrefix(ct, "application/rss+xml") {
		t.Errorf("Content-Type = %q", ct)
	}
	var feed rssFeed
	if err := xml.Unmarshal([]byte(raw), &feed); err != nil {
		t.Fatalf("bad XML: %v", err)
	}
	if len(feed.Channel.Items) != len(site.Posts) || !strings.Contains(raw, `rel="self"`) {
		t.Errorf("items=%d/%d self=%v", len(feed.Channel.Items), len(site.Posts), strings.Contains(raw, `rel="self"`))
	}
	for _, item := range feed.Channel.Items {
		if item.Title == "" || item.PubDate == "" || (!strings.HasPrefix(item.Link, "http://") && !strings.HasPrefix(item.Link, "https://")) ||
			!item.GUID.IsPermaLink || item.GUID.Value != item.Link {
			t.Errorf("bad item: %+v", item)
		}
		if strings.Contains(item.Link, "tags-are-just-strings") || strings.Contains(item.Link, "scheduled-for-later") {
			t.Errorf("hidden post in feed: %s", item.Link)
		}
	}
}

func TestJSONFeed(t *testing.T) {
	srv, site := startServer(t)
	_, raw, _ := get(t, srv, "/feed.json")
	var feed jsonFeed
	if err := json.Unmarshal([]byte(raw), &feed); err != nil {
		t.Fatalf("bad JSON: %v", err)
	}
	if feed.Version != "https://jsonfeed.org/version/1.1" || len(feed.Items) != len(site.Posts) {
		t.Errorf("version=%q items=%d/%d", feed.Version, len(feed.Items), len(site.Posts))
	}
	for _, item := range feed.Items {
		if item.ID == "" || item.URL == "" || item.DatePublished == "" {
			t.Errorf("incomplete item: %+v", item)
		}
	}
}

func TestSitemapCoversPublishedRoutes(t *testing.T) {
	srv, site := startServer(t)
	_, body, _ := get(t, srv, "/sitemap.xml")
	for _, p := range site.Posts {
		if !strings.Contains(body, "/posts/"+p.Slug) {
			t.Errorf("missing /posts/%s", p.Slug)
		}
	}
	for _, tag := range site.Tags {
		if !strings.Contains(body, "/tags/"+tag.Slug) {
			t.Errorf("missing /tags/%s", tag.Slug)
		}
	}
	for _, hidden := range []string{"tags-are-just-strings", "scheduled-for-later"} {
		if strings.Contains(body, hidden) {
			t.Errorf("sitemap lists hidden %s", hidden)
		}
	}
	var doc struct {
		URLs []struct {
			Loc string `xml:"loc"`
		} `xml:"url"`
	}
	if err := xml.Unmarshal([]byte(body), &doc); err != nil || len(doc.URLs) == 0 {
		t.Fatalf("sitemap XML: err=%v urls=%d", err, len(doc.URLs))
	}
	for _, u := range doc.URLs {
		parsed, err := url.Parse(u.Loc)
		if err != nil || !parsed.IsAbs() {
			t.Errorf("bad loc %q: %v", u.Loc, err)
		}
		if parsed != nil && parsed.Path == "/search" {
			t.Error("sitemap lists /search")
		}
	}
}

func TestRobotsDisallowsSearch(t *testing.T) {
	srv, _ := startServer(t)
	if status, body, _ := get(t, srv, "/robots.txt"); status != http.StatusOK || !strings.Contains(body, "Disallow: /search") || !strings.Contains(body, "Sitemap:") {
		t.Errorf("bad robots.txt (%d): %s", status, body)
	}
}

func TestFeedLinksUseRequestHost(t *testing.T) {
	srv, _ := startServer(t)
	_, body, _ := get(t, srv, "/feed.xml")
	if !strings.Contains(body, srv.URL+"/posts/") {
		t.Errorf("feed links do not use %s", srv.URL)
	}
}

func TestPaginationLinksChain(t *testing.T) {
	srv, site := startServer(t)
	if (len(site.Posts)+postsPerPage-1)/postsPerPage < 2 {
		t.Skip("single page corpus")
	}
	_, first, _ := get(t, srv, "/")
	if !strings.Contains(first, "/page/2") || strings.Contains(first, "Newer posts") {
		t.Error("page 1 pagination mismatch")
	}
	if status, second, _ := get(t, srv, "/page/2"); status != http.StatusOK || !strings.Contains(second, "Newer posts") || strings.Contains(second, `href="/page/1"`) {
		t.Errorf("page 2 pagination mismatch (status=%d)", status)
	}
}

var idAttrRe = regexp.MustCompile(`\sid="([^"]+)"`)

func TestNoDuplicateElementIDs(t *testing.T) {
	srv, site := startServer(t)
	paths := []string{"/", "/tags", "/archive", "/search", "/search?q=markdown"}
	for _, p := range site.Posts {
		paths = append(paths, "/posts/"+p.Slug)
	}
	for _, tag := range site.Tags {
		paths = append(paths, "/tags/"+tag.Slug)
	}
	for _, page := range site.Pages {
		paths = append(paths, "/"+page.Slug)
	}
	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			_, body, _ := get(t, srv, path)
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
				t.Errorf("duplicate ids: %v", dupes)
			}
		})
	}
}

func TestLoadEmbeddedContent(t *testing.T) {
	site := loadTestSite(t)
	if len(site.Posts) == 0 || len(site.Pages) == 0 {
		t.Fatalf("posts=%d pages=%d", len(site.Posts), len(site.Pages))
	}
	for i := 1; i < len(site.Posts); i++ {
		if site.Posts[i].Date.After(site.Posts[i-1].Date) {
			t.Errorf("out of order: %s after %s", site.Posts[i].Slug, site.Posts[i-1].Slug)
		}
	}
	for _, p := range site.Posts {
		if p.Title == "" || p.Summary == "" || p.Date.IsZero() || p.HTML == "" || p.ReadingMinutes() < 1 {
			t.Errorf("%s incomplete: %+v", p.Slug, p)
		}
	}
}

func TestDraftAndScheduledPostsAreHidden(t *testing.T) {
	site := loadTestSite(t)
	for _, tc := range []struct {
		slug              string
		isDraft, isFuture bool
	}{
		{"tags-are-just-strings", true, false},
		{"scheduled-for-later", false, true},
	} {
		t.Run(tc.slug, func(t *testing.T) {
			p, ok := site.PostBySlug(tc.slug)
			if !ok || p.Draft != tc.isDraft || p.Future != tc.isFuture || p.Published() {
				t.Fatalf("bad hidden post %s: ok=%v draft=%v future=%v", tc.slug, ok, p.Draft, p.Future)
			}
			for _, pub := range site.Posts {
				if pub.Slug == tc.slug {
					t.Errorf("%s leaked into Site.Posts", tc.slug)
				}
			}
			for _, tag := range p.Tags {
				posts, _, _ := site.PostsByTag(TagSlug(tag))
				for _, tp := range posts {
					if tp.Slug == tc.slug {
						t.Errorf("%s leaked under tag %q", tc.slug, tag)
					}
				}
			}
			for _, r := range site.Search("the") {
				if r.Post.Slug == tc.slug {
					t.Errorf("%s leaked into search", tc.slug)
				}
			}
		})
	}
}

func TestNeighbourLinks(t *testing.T) {
	posts := loadTestSite(t).Posts
	if posts[0].Next != nil || posts[len(posts)-1].Prev != nil {
		t.Error("boundary neighbour not nil")
	}
	for i, p := range posts {
		if (i > 0 && p.Next != posts[i-1]) || (i < len(posts)-1 && p.Prev != posts[i+1]) {
			t.Errorf("%s bad neighbours", p.Slug)
		}
	}
}

func TestTagIndex(t *testing.T) {
	site := loadTestSite(t)
	if len(site.Tags) == 0 {
		t.Fatal("no tags built")
	}
	for i := 1; i < len(site.Tags); i++ {
		a, b := site.Tags[i-1], site.Tags[i]
		if b.Count > a.Count || (a.Count == b.Count && a.Slug > b.Slug) {
			t.Errorf("tags out of order: %+v before %+v", a, b)
		}
	}
	for _, tag := range site.Tags {
		if posts, label, ok := site.PostsByTag(tag.Slug); !ok || len(posts) != tag.Count || label != tag.Tag {
			t.Errorf("tag %s mismatch: ok=%v len=%d label=%q", tag.Slug, ok, len(posts), label)
		}
	}
}

func TestSearchRanking(t *testing.T) {
	site := loadTestSite(t)
	results := site.Search("Frontmatter")
	if len(results) == 0 || results[0].Post.Slug != "frontmatter-reference" {
		t.Fatalf("top hit mismatch: %+v", results)
	}
	for _, r := range results {
		if r.Snippet == "" {
			t.Errorf("%s empty snippet", r.Post.Slug)
		}
	}
	if len(site.Search("  ")) != 0 || len(site.Search("zzzznotarealword")) != 0 {
		t.Error("expected empty search results")
	}
}

func TestRelatedPostsShareTags(t *testing.T) {
	site := loadTestSite(t)
	p, ok := site.PostBySlug("frontmatter-reference")
	if !ok {
		t.Fatal("fixture post missing")
	}
	related := site.Related(p, 3)
	if len(related) == 0 || len(related) > 3 {
		t.Fatalf("related count = %d", len(related))
	}
	want := map[string]bool{}
	for _, tag := range p.Tags {
		want[TagSlug(tag)] = true
	}
	for _, r := range related {
		if r.Slug == p.Slug || !slices.ContainsFunc(r.Tags, func(tag string) bool { return want[TagSlug(tag)] }) {
			t.Errorf("invalid related post %s", r.Slug)
		}
	}
}

func TestLoadRejectsBadContent(t *testing.T) {
	good := "---\ndate: 2026-01-01\n---\n\n# Fine\n\nBody.\n"
	for _, tc := range []struct {
		name    string
		files   map[string]string
		wantErr string
	}{
		{"missing date", map[string]string{"posts/a.md": "# No date\n\nBody.\n"}, "missing `date:`"},
		{"unparseable date", map[string]string{"posts/a.md": "---\ndate: last tuesday\n---\n\n# T\n\nBody.\n"}, "unparseable date"},
		{"no title", map[string]string{"posts/a.md": "---\ndate: 2026-01-01\n---\n\nJust a body.\n"}, "no title"},
		{"duplicate slug", map[string]string{"posts/a.md": good, "posts/b.md": "---\ndate: 2026-01-02\nslug: a\n---\n\n# Other\n\nBody.\n"}, "duplicate slug"},
		{"every post is a draft", map[string]string{"posts/a.md": "---\ndate: 2026-01-01\ndraft: true\n---\n\n# T\n\nBody.\n"}, "no published posts"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fsys := fstest.MapFS{}
			for name, body := range tc.files {
				fsys[name] = &fstest.MapFile{Data: []byte(body)}
			}
			if _, err := Load(fsys, loadClock); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("err = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestFrontmatterHandling(t *testing.T) {
	src := "---\ndate: 2026-01-02\nslug: custom-slug\nsummary: An explicit summary.\nauthor: Someone\ntags: Go, go, Markdown ,, static site\n---\n\n# The title\n\nFirst paragraph.\n"
	post, err := parsePost(src, "filename-stem", loadClock)
	if err != nil {
		t.Fatalf("parsePost: %v", err)
	}
	if post.Slug != "custom-slug" || post.Title != "The title" || post.Summary != "An explicit summary." || post.Author != "Someone" ||
		!slices.Equal(post.Tags, []string{"Go", "Markdown", "static site"}) {
		t.Errorf("parsed mismatch: %+v", post)
	}
	if strings.Contains(post.Body, "date:") || strings.Contains(post.Body, "summary:") || strings.Contains(post.Body, "# The title") || !strings.Contains(post.Body, "First paragraph.") {
		t.Errorf("unexpected Body: %q", post.Body)
	}
}

func TestSummaryFallsBackToFirstParagraph(t *testing.T) {
	post, err := parsePost("---\ndate: 2026-01-02\n---\n\n# T\n\n## A heading first\n\nThe real opening paragraph.\n", "x", loadClock)
	if err != nil || post.Summary != "The real opening paragraph." {
		t.Errorf("summary = %q, err=%v", post.Summary, err)
	}
}

func TestTagSlug(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"Go", "go"}, {"static site", "static-site"}, {"  Spaced  Out  ", "spaced-out"},
		{"C++", "c"}, {"Ünicode Tag", "ünicode-tag"}, {"-leading-and-trailing-", "leading-and-trailing"}, {"", ""},
	} {
		if got := TagSlug(tc.in); got != tc.want {
			t.Errorf("TagSlug(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestReadingMinutesRoundsUp(t *testing.T) {
	for _, tc := range []struct{ words, want int }{{0, 1}, {1, 1}, {199, 1}, {200, 1}, {201, 2}, {400, 2}, {401, 3}} {
		if got := (&Post{Words: tc.words}).ReadingMinutes(); got != tc.want {
			t.Errorf("%d words = %d, want %d", tc.words, got, tc.want)
		}
	}
}
