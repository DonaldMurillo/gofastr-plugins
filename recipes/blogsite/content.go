package main

import (
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/DonaldMurillo/gofastr/core/markdown"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework/ui"
)

const wordsPerMinute = 200

type Post struct {
	Slug, Title, Summary, Author, Cover, Body string
	Date                                      time.Time
	Tags                                      []string
	Draft, Future                             bool
	HTML                                      render.HTML
	Words                                     int
	Prev, Next                                *Post
}

func (p *Post) Published() bool     { return !p.Draft && !p.Future }
func (p *Post) ReadingMinutes() int { return max((p.Words+wordsPerMinute-1)/wordsPerMinute, 1) }

type Page struct {
	Slug, Title, Menu string
	Order             int
	HTML              render.HTML
}
type TagCount struct {
	Tag, Slug string
	Count     int
}
type Site struct {
	Posts      []*Post
	All        []*Post
	Pages      []*Page
	Tags       []TagCount
	bySlug     map[string]*Post
	pageBySlug map[string]*Page
	byTag      map[string][]*Post
	tagLabel   map[string]string
}

func (s *Site) PostBySlug(slug string) (*Post, bool) { p, ok := s.bySlug[slug]; return p, ok }
func (s *Site) PageBySlug(slug string) (*Page, bool) { p, ok := s.pageBySlug[slug]; return p, ok }
func (s *Site) PostsByTag(tagSlug string) ([]*Post, string, bool) {
	posts, ok := s.byTag[tagSlug]
	return posts, s.tagLabel[tagSlug], ok
}

func (s *Site) Related(p *Post, limit int) []*Post {
	if limit <= 0 {
		return nil
	}
	want := make(map[string]bool, len(p.Tags))
	for _, t := range p.Tags {
		want[TagSlug(t)] = true
	}
	type scored struct {
		post  *Post
		score int
	}
	var candidates []scored
	for _, other := range s.Posts {
		if other.Slug == p.Slug {
			continue
		}
		score := 0
		for _, t := range other.Tags {
			if want[TagSlug(t)] {
				score++
			}
		}
		if score > 0 {
			candidates = append(candidates, scored{other, score})
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].score > candidates[j].score })
	out := make([]*Post, 0, min(limit, len(candidates)))
	for _, c := range candidates[:min(limit, len(candidates))] {
		out = append(out, c.post)
	}
	return out
}

type SearchResult struct {
	Post    *Post
	Snippet string
}

func (s *Site) Search(query string) []SearchResult {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil
	}
	type scored struct {
		res   SearchResult
		score int
	}
	var hits []scored
	for _, p := range s.Posts {
		score := 0
		switch {
		case strings.Contains(strings.ToLower(p.Title), q):
			score = 3
		case strings.Contains(strings.ToLower(p.Summary), q):
			score = 2
		case strings.Contains(strings.ToLower(p.Body), q):
			score = 1
		}
		if score > 0 {
			hits = append(hits, scored{SearchResult{Post: p, Snippet: snippet(p, q)}, score})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	out := make([]SearchResult, len(hits))
	for i, h := range hits {
		out[i] = h.res
	}
	return out
}

func snippet(p *Post, q string) string {
	body := plainText(p.Body)
	idx := strings.Index(strings.ToLower(body), q)
	if idx < 0 {
		if p.Summary != "" {
			return p.Summary
		}
		return truncate(body, 200)
	}
	start, end := max(idx-100, 0), min(idx+len(q)+100, len(body))
	out := body[start:end]
	if start > 0 {
		out = "…" + out
	}
	if end < len(body) {
		out += "…"
	}
	return out
}

func Load(fsys fs.FS, now time.Time) (*Site, error) {
	site := &Site{
		bySlug: map[string]*Post{}, pageBySlug: map[string]*Page{},
		byTag: map[string][]*Post{}, tagLabel: map[string]string{},
	}
	if err := loadPosts(fsys, now, site); err != nil {
		return nil, err
	}
	if err := loadPages(fsys, site); err != nil {
		return nil, err
	}
	sort.Slice(site.All, func(i, j int) bool {
		a, b := site.All[i], site.All[j]
		if a.Date.Equal(b.Date) {
			return a.Slug < b.Slug
		}
		return a.Date.After(b.Date)
	})
	for _, p := range site.All {
		if p.Published() {
			site.Posts = append(site.Posts, p)
		}
	}
	for i, p := range site.Posts {
		if i > 0 {
			p.Next = site.Posts[i-1]
		}
		if i < len(site.Posts)-1 {
			p.Prev = site.Posts[i+1]
		}
	}
	buildTagIndex(site)
	sort.Slice(site.Pages, func(i, j int) bool {
		if site.Pages[i].Order != site.Pages[j].Order {
			return site.Pages[i].Order < site.Pages[j].Order
		}
		return site.Pages[i].Slug < site.Pages[j].Slug
	})
	if len(site.Posts) == 0 {
		return nil, fmt.Errorf("blogsite: no published posts found; content/posts is empty or every post is a draft")
	}
	return site, nil
}

func loadPosts(fsys fs.FS, now time.Time, site *Site) error {
	entries, err := fs.ReadDir(fsys, "posts")
	if err != nil {
		return fmt.Errorf("blogsite: reading posts/: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		name := path.Join("posts", e.Name())
		src, err := fs.ReadFile(fsys, name)
		if err != nil {
			return fmt.Errorf("blogsite: reading %s: %w", name, err)
		}
		post, err := parsePost(string(src), strings.TrimSuffix(e.Name(), ".md"), now)
		if err != nil {
			return fmt.Errorf("blogsite: %s: %w", name, err)
		}
		if _, dup := site.bySlug[post.Slug]; dup {
			return fmt.Errorf("blogsite: %s: duplicate slug %q", name, post.Slug)
		}
		site.bySlug[post.Slug] = post
		site.All = append(site.All, post)
	}
	return nil
}

func loadPages(fsys fs.FS, site *Site) error {
	entries, err := fs.ReadDir(fsys, "pages")
	if err != nil {
		if _, statErr := fs.Stat(fsys, "pages"); statErr != nil {
			return nil
		}
		return fmt.Errorf("blogsite: reading pages/: %w", err)
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		name := path.Join("pages", e.Name())
		src, err := fs.ReadFile(fsys, name)
		if err != nil {
			return fmt.Errorf("blogsite: reading %s: %w", name, err)
		}
		doc := markdown.Render(string(src))
		slug := strings.TrimSuffix(e.Name(), ".md")
		if v := doc.Frontmatter["slug"]; v != "" {
			slug = v
		}
		if doc.Title == "" {
			return fmt.Errorf("blogsite: %s: no title (add an H1 or a `title:` frontmatter key)", name)
		}
		if _, dup := site.pageBySlug[slug]; dup {
			return fmt.Errorf("blogsite: %s: duplicate slug %q", name, slug)
		}
		order, _ := strconv.Atoi(strings.TrimSpace(doc.Frontmatter["order"]))
		page := &Page{
			Slug: slug, Title: doc.Title, Menu: doc.Frontmatter["menu"], Order: order,
			HTML: renderProse(stripLeadingH1(stripFrontmatter(string(src)))),
		}
		site.pageBySlug[slug] = page
		site.Pages = append(site.Pages, page)
	}
	return nil
}

func parsePost(src, defaultSlug string, now time.Time) (*Post, error) {
	doc := markdown.Render(src)
	fm := doc.Frontmatter
	if doc.Title == "" {
		return nil, fmt.Errorf("no title (add an H1 or a `title:` frontmatter key)")
	}
	date, err := parseDate(fm["date"])
	if err != nil {
		return nil, err
	}
	slug := defaultSlug
	if v := fm["slug"]; v != "" {
		slug = v
	}
	body := stripLeadingH1(stripFrontmatter(src))
	post := &Post{
		Slug: slug, Title: doc.Title, Summary: fm["summary"], Author: fm["author"], Date: date,
		Tags: parseTags(fm["tags"]), Cover: fm["cover"], Draft: fm["draft"] == "true", Future: date.After(now),
		HTML: renderProse(body), Body: body, Words: len(strings.Fields(plainText(body))),
	}
	if post.Summary == "" {
		post.Summary = firstParagraph(body)
	}
	return post, nil
}

func parseDate(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, fmt.Errorf("missing `date:` frontmatter key")
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04", "2006-01-02"} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unparseable date %q (want 2006-01-02 or RFC 3339)", raw)
}

func parseTags(raw string) []string {
	var out []string
	seen := map[string]bool{}
	for _, t := range strings.Split(raw, ",") {
		if t = strings.TrimSpace(t); t != "" {
			if key := TagSlug(t); !seen[key] {
				seen[key] = true
				out = append(out, t)
			}
		}
	}
	return out
}

func buildTagIndex(site *Site) {
	for _, p := range site.Posts {
		for _, t := range p.Tags {
			key := TagSlug(t)
			if _, ok := site.tagLabel[key]; !ok {
				site.tagLabel[key] = t
			}
			site.byTag[key] = append(site.byTag[key], p)
		}
	}
	for key, posts := range site.byTag {
		site.Tags = append(site.Tags, TagCount{Tag: site.tagLabel[key], Slug: key, Count: len(posts)})
	}
	sort.Slice(site.Tags, func(i, j int) bool {
		if site.Tags[i].Count != site.Tags[j].Count {
			return site.Tags[i].Count > site.Tags[j].Count
		}
		return site.Tags[i].Slug < site.Tags[j].Slug
	})
}

func TagSlug(tag string) string {
	var b strings.Builder
	lastDash := true
	for _, r := range strings.ToLower(strings.TrimSpace(tag)) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			lastDash = false
		case !lastDash:
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

func renderProse(body string) render.HTML {
	if strings.TrimSpace(body) == "" {
		return ""
	}
	return ui.Markdown(ui.MarkdownConfig{Source: body})
}

func stripLeadingH1(body string) string {
	lines := strings.Split(body, "\n")
	i := 0
	for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	if i >= len(lines) || !strings.HasPrefix(strings.TrimSpace(lines[i]), "# ") {
		return body
	}
	for i++; i < len(lines) && strings.TrimSpace(lines[i]) == ""; i++ {
	}
	return strings.Join(lines[i:], "\n")
}

func stripFrontmatter(src string) string {
	lines := strings.Split(src, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return src
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			return strings.Join(lines[i+1:], "\n")
		}
	}
	return src
}

func firstParagraph(body string) string {
	for _, block := range strings.Split(body, "\n\n") {
		block = strings.TrimSpace(block)
		if block == "" || strings.HasPrefix(block, "#") || strings.HasPrefix(block, "```") ||
			strings.HasPrefix(block, ">") || strings.HasPrefix(block, "|") {
			continue
		}
		return truncate(plainText(block), 200)
	}
	return ""
}

var mdStripReplacer = strings.NewReplacer("**", "", "__", "", "`", "", "*", "", "_", "", "\n", " ", "\r", " ", "#", "")

func plainText(md string) string {
	return strings.Join(strings.Fields(mdStripReplacer.Replace(md)), " ")
}

func truncate(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return s
	}
	cut := string(runes[:limit])
	if i := strings.LastIndexByte(cut, ' '); i > limit/2 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,.;:") + "…"
}
