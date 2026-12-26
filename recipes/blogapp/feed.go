package main

import (
	"encoding/xml"
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

func baseURL(r *http.Request) string {
	if v := strings.TrimRight(os.Getenv("SITE_URL"), "/"); v != "" {
		return v
	}
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

type rssFeed struct {
	XMLName xml.Name   `xml:"rss"`
	Version string     `xml:"version,attr"`
	Atom    string     `xml:"xmlns:atom,attr"`
	Channel rssChannel `xml:"channel"`
}
type rssChannel struct {
	Title       string    `xml:"title"`
	Link        string    `xml:"link"`
	Description string    `xml:"description"`
	Language    string    `xml:"language"`
	Generator   string    `xml:"generator"`
	LastBuild   string    `xml:"lastBuildDate,omitempty"`
	AtomLink    atomLink  `xml:"atom:link"`
	Items       []rssItem `xml:"item"`
}
type atomLink struct {
	Href string `xml:"href,attr"`
	Rel  string `xml:"rel,attr"`
	Type string `xml:"type,attr"`
}
type rssItem struct {
	Title       string   `xml:"title"`
	Link        string   `xml:"link"`
	GUID        rssGUID  `xml:"guid"`
	PubDate     string   `xml:"pubDate"`
	Description string   `xml:"description"`
	Categories  []string `xml:"category,omitempty"`
}
type rssGUID struct {
	Value       string `xml:",chardata"`
	IsPermaLink bool   `xml:"isPermaLink,attr"`
}

func writeXML(w http.ResponseWriter, contentType string, v any) {
	w.Header().Set("Content-Type", contentType)
	w.Write([]byte(xml.Header))
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	_ = enc.Encode(v)
}

func (a *app) handleFeed(w http.ResponseWriter, r *http.Request) {
	posts, err := a.store.Published()
	if err != nil {
		serverError(w, err)
		return
	}
	base := baseURL(r)
	feed := rssFeed{
		Version: "2.0", Atom: "http://www.w3.org/2005/Atom",
		Channel: rssChannel{
			Title: siteName, Link: base + "/", Description: tagline, Language: "en",
			Generator: "gofastr-plugins/recipes/blogapp",
			AtomLink:  atomLink{Href: base + "/feed.xml", Rel: "self", Type: "application/rss+xml"},
		},
	}
	if len(posts) > 0 {
		feed.Channel.LastBuild = posts[0].Date().Format(time.RFC1123Z)
	}
	for _, p := range posts {
		u := base + "/posts/" + p.Slug
		feed.Channel.Items = append(feed.Channel.Items, rssItem{
			Title: p.Title, Link: u, GUID: rssGUID{Value: u, IsPermaLink: true},
			PubDate: p.Date().Format(time.RFC1123Z), Description: p.Summary, Categories: p.Tags,
		})
	}
	writeXML(w, "application/rss+xml; charset=utf-8", feed)
}

type urlSet struct {
	XMLName xml.Name   `xml:"urlset"`
	NS      string     `xml:"xmlns,attr"`
	URLs    []sitemapU `xml:"url"`
}
type sitemapU struct {
	Loc     string `xml:"loc"`
	LastMod string `xml:"lastmod,omitempty"`
}

func (a *app) handleSitemap(w http.ResponseWriter, r *http.Request) {
	posts, err := a.store.Published()
	if err != nil {
		serverError(w, err)
		return
	}
	tags, err := a.store.Tags()
	if err != nil {
		serverError(w, err)
		return
	}
	base := baseURL(r)
	set := urlSet{NS: "http://www.sitemaps.org/schemas/sitemap/0.9"}
	add := func(path, lastmod string) { set.URLs = append(set.URLs, sitemapU{Loc: base + path, LastMod: lastmod}) }
	newest := ""
	if len(posts) > 0 {
		newest = posts[0].Date().Format("2006-01-02")
	}
	add("/", newest)
	add("/archive", newest)
	add("/tags", newest)
	for _, p := range posts {
		add("/posts/"+p.Slug, p.UpdatedAt.Format("2006-01-02"))
	}
	for _, t := range tags {
		add("/tags/"+t.Slug, newest)
	}
	writeXML(w, "application/xml; charset=utf-8", set)
}

func (a *app) handleRobots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Write([]byte("User-agent: *\nDisallow: /admin\nDisallow: /search\nSitemap: " + baseURL(r) + "/sitemap.xml\n"))
}

func serverError(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrNotStorable) {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	log.Printf("blogapp: %v", err)
	http.Error(w, "internal server error", http.StatusInternalServerError)
}
