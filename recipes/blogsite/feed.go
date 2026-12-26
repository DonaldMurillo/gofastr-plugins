package main

import (
	"encoding/json"
	"encoding/xml"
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
	Author      string   `xml:"author,omitempty"`
	Categories  []string `xml:"category,omitempty"`
}
type rssGUID struct {
	Value       string `xml:",chardata"`
	IsPermaLink bool   `xml:"isPermaLink,attr"`
}

func rssHandler(site *Site) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		base := baseURL(r)
		feed := rssFeed{
			Version: "2.0", Atom: "http://www.w3.org/2005/Atom",
			Channel: rssChannel{
				Title: siteName, Link: base + "/", Description: tagline, Language: "en",
				Generator: "gofastr-plugins/recipes/blogsite",
				AtomLink:  atomLink{Href: base + "/feed.xml", Rel: "self", Type: "application/rss+xml"},
			},
		}
		if len(site.Posts) > 0 {
			feed.Channel.LastBuild = site.Posts[0].Date.Format(time.RFC1123Z)
		}
		for _, p := range site.Posts {
			u := base + "/posts/" + p.Slug
			feed.Channel.Items = append(feed.Channel.Items, rssItem{
				Title: p.Title, Link: u, GUID: rssGUID{Value: u, IsPermaLink: true},
				PubDate: p.Date.Format(time.RFC1123Z), Description: p.Summary, Categories: p.Tags,
			})
		}
		w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
		w.Write([]byte(xml.Header))
		enc := xml.NewEncoder(w)
		enc.Indent("", "  ")
		_ = enc.Encode(feed)
	}
}

type jsonFeed struct {
	Version     string     `json:"version"`
	Title       string     `json:"title"`
	HomePageURL string     `json:"home_page_url"`
	FeedURL     string     `json:"feed_url"`
	Description string     `json:"description"`
	Language    string     `json:"language"`
	Items       []jsonItem `json:"items"`
}
type jsonItem struct {
	ID            string       `json:"id"`
	URL           string       `json:"url"`
	Title         string       `json:"title"`
	Summary       string       `json:"summary,omitempty"`
	DatePublished string       `json:"date_published"`
	Tags          []string     `json:"tags,omitempty"`
	Authors       []jsonAuthor `json:"authors,omitempty"`
	Image         string       `json:"image,omitempty"`
}
type jsonAuthor struct {
	Name string `json:"name"`
}

func jsonFeedHandler(site *Site) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		base := baseURL(r)
		feed := jsonFeed{
			Version: "https://jsonfeed.org/version/1.1", Title: siteName,
			HomePageURL: base + "/", FeedURL: base + "/feed.json",
			Description: tagline, Language: "en", Items: make([]jsonItem, 0, len(site.Posts)),
		}
		for _, p := range site.Posts {
			u := base + "/posts/" + p.Slug
			item := jsonItem{ID: u, URL: u, Title: p.Title, Summary: p.Summary, DatePublished: p.Date.Format(time.RFC3339), Tags: p.Tags, Image: p.Cover}
			if p.Author != "" {
				item.Authors = []jsonAuthor{{Name: p.Author}}
			}
			feed.Items = append(feed.Items, item)
		}
		w.Header().Set("Content-Type", "application/feed+json; charset=utf-8")
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		_ = enc.Encode(feed)
	}
}

func registerFeeds(site *Site, rt interface{ Get(string, http.Handler) }) {
	rt.Get("/feed.xml", rssHandler(site))
	rt.Get("/feed.json", jsonFeedHandler(site))
}
