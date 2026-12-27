package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/DonaldMurillo/gofastr/core/textsafe"
)

var (
	ErrNotFound    = errors.New("blogapp: post not found")
	ErrNotStorable = errors.New("blogapp: text holds a NUL byte or invalid UTF-8")
)

const (
	StatusDraft     = "draft"
	StatusPublished = "published"
	postColumns     = `id, title, slug, summary, tags, body_json, body_md, status, created_at, updated_at, published_at`
)

type Post struct {
	ID, Title, Slug, Summary, BodyJSON, BodyMD, Status string
	Tags                                               []string
	CreatedAt, UpdatedAt, PublishedAt                  time.Time
}

func (p *Post) Published() bool { return p.Status == StatusPublished }
func (p *Post) Date() time.Time {
	if !p.PublishedAt.IsZero() {
		return p.PublishedAt
	}
	return p.UpdatedAt
}
func (p *Post) ReadingMinutes() int {
	return max((len(strings.Fields(p.BodyMD))+199)/200, 1)
}

type Store struct{ db *sql.DB }

func NewStore(db *sql.DB) (*Store, error) {
	s := &Store{db: db}
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS posts (
			id TEXT NOT NULL PRIMARY KEY, title TEXT NOT NULL, slug TEXT NOT NULL UNIQUE,
			summary TEXT NOT NULL DEFAULT '', tags TEXT NOT NULL DEFAULT '',
			body_json TEXT NOT NULL DEFAULT '', body_md TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'draft',
			created_at TEXT NOT NULL, updated_at TEXT NOT NULL, published_at TEXT NOT NULL DEFAULT ''
		)`,
		`CREATE TABLE IF NOT EXISTS images (
			id TEXT NOT NULL PRIMARY KEY, mime TEXT NOT NULL,
			name TEXT NOT NULL DEFAULT '', data TEXT NOT NULL, created_at TEXT NOT NULL
		)`,
	} {
		if _, err := s.db.Exec(stmt); err != nil {
			return nil, fmt.Errorf("blogapp: migrate: %w", err)
		}
	}
	return s, nil
}

func scanPost(sc interface{ Scan(...any) error }) (*Post, error) {
	var p Post
	var tags, created, updated, published string
	if err := sc.Scan(&p.ID, &p.Title, &p.Slug, &p.Summary, &tags, &p.BodyJSON,
		&p.BodyMD, &p.Status, &created, &updated, &published); err != nil {
		return nil, err
	}
	p.Tags, p.CreatedAt, p.UpdatedAt, p.PublishedAt = splitTags(tags), parseTime(created), parseTime(updated), parseTime(published)
	return &p, nil
}

func (s *Store) Create(p *Post) (*Post, error) {
	now := time.Now().UTC()
	p.ID, p.CreatedAt, p.UpdatedAt = newID(), now, now
	if p.Status == "" {
		p.Status = StatusDraft
	}
	slug, err := s.uniqueSlug(p.Slug, p.Title, "")
	if err != nil {
		return nil, err
	}
	p.Slug = slug
	if _, err = s.db.Exec(`INSERT INTO posts (`+postColumns+`) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		p.ID, p.Title, p.Slug, p.Summary, joinTags(p.Tags), p.BodyJSON, p.BodyMD,
		p.Status, fmtTime(p.CreatedAt), fmtTime(p.UpdatedAt), fmtTime(p.PublishedAt)); err != nil {
		return nil, fmt.Errorf("blogapp: create post: %w", err)
	}
	return p, nil
}

func (s *Store) Update(p *Post) error {
	slug, err := s.uniqueSlug(p.Slug, p.Title, p.ID)
	if err != nil {
		return err
	}
	p.Slug, p.UpdatedAt = slug, time.Now().UTC()
	if _, err = s.db.Exec(`UPDATE posts SET title=?, slug=?, summary=?, tags=?, status=?, updated_at=?, published_at=? WHERE id=?`,
		p.Title, p.Slug, p.Summary, joinTags(p.Tags), p.Status, fmtTime(p.UpdatedAt), fmtTime(p.PublishedAt), p.ID); err != nil {
		return fmt.Errorf("blogapp: update post: %w", err)
	}
	return nil
}

func (s *Store) UpdateBody(id, bodyJSON, bodyMD string) error {
	if !textsafe.Storable(id) || !textsafe.Storable(bodyJSON) || !textsafe.Storable(bodyMD) {
		return ErrNotStorable
	}
	res, err := s.db.Exec(`UPDATE posts SET body_json=?, body_md=?, updated_at=? WHERE id=?`,
		bodyJSON, bodyMD, fmtTime(time.Now().UTC()), id)
	if err != nil {
		return fmt.Errorf("blogapp: update body: %w", err)
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) SetStatus(id, status string) error {
	p, err := s.ByID(id)
	if err != nil {
		return err
	}
	p.Status = status
	if status == StatusPublished && p.PublishedAt.IsZero() {
		p.PublishedAt = time.Now().UTC()
	}
	return s.Update(p)
}

func (s *Store) Delete(id string) error {
	if !textsafe.Storable(id) {
		return ErrNotStorable
	}
	if _, err := s.db.Exec(`DELETE FROM posts WHERE id=?`, id); err != nil {
		return fmt.Errorf("blogapp: delete post: %w", err)
	}
	return nil
}

func (s *Store) queryOne(col, val, op string) (*Post, error) {
	p, err := scanPost(s.db.QueryRow(`SELECT `+postColumns+` FROM posts WHERE `+col+`=?`, val))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("blogapp: %s: %w", op, err)
	}
	return p, nil
}

func (s *Store) ByID(id string) (*Post, error) {
	if !textsafe.Storable(id) {
		return nil, ErrNotStorable
	}
	return s.queryOne("id", id, "post by id")
}

func (s *Store) BySlug(slug string) (*Post, error) { return s.queryOne("slug", slug, "post by slug") }

func (s *Store) Published() ([]*Post, error) {
	return s.query(`SELECT `+postColumns+` FROM posts WHERE status=? ORDER BY published_at DESC, created_at DESC`, StatusPublished)
}

func (s *Store) All() ([]*Post, error) {
	return s.query(`SELECT ` + postColumns + ` FROM posts ORDER BY updated_at DESC`)
}

func (s *Store) query(q string, args ...any) ([]*Post, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, fmt.Errorf("blogapp: query posts: %w", err)
	}
	defer rows.Close()
	var out []*Post
	for rows.Next() {
		p, err := scanPost(rows)
		if err != nil {
			return nil, fmt.Errorf("blogapp: scan post: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) PublishedByTag(tagSlug string) ([]*Post, error) {
	posts, err := s.Published()
	if err != nil {
		return nil, err
	}
	var out []*Post
	for _, p := range posts {
		for _, t := range p.Tags {
			if TagSlug(t) == tagSlug {
				out = append(out, p)
				break
			}
		}
	}
	return out, nil
}

type TagCount struct {
	Tag, Slug string
	Count     int
}

func (s *Store) Tags() ([]TagCount, error) {
	posts, err := s.Published()
	if err != nil {
		return nil, err
	}
	counts, labels := map[string]int{}, map[string]string{}
	for _, p := range posts {
		for _, t := range p.Tags {
			if slug := TagSlug(t); slug != "" {
				if _, ok := labels[slug]; !ok {
					labels[slug] = t
				}
				counts[slug]++
			}
		}
	}
	out := make([]TagCount, 0, len(counts))
	for slug, n := range counts {
		out = append(out, TagCount{Tag: labels[slug], Slug: slug, Count: n})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Slug < out[j].Slug
	})
	return out, nil
}

func (s *Store) Search(query string) ([]*Post, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil, nil
	}
	posts, err := s.Published()
	if err != nil {
		return nil, err
	}
	type scored struct {
		post  *Post
		score int
	}
	var hits []scored
	for _, p := range posts {
		switch {
		case strings.Contains(strings.ToLower(p.Title), q):
			hits = append(hits, scored{p, 3})
		case strings.Contains(strings.ToLower(p.Summary), q):
			hits = append(hits, scored{p, 2})
		case strings.Contains(strings.ToLower(p.BodyMD), q):
			hits = append(hits, scored{p, 1})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	out := make([]*Post, len(hits))
	for i, h := range hits {
		out[i] = h.post
	}
	return out, nil
}

type Image struct{ ID, Mime, Name, Data string }

func (s *Store) PutImage(img *Image) (string, error) {
	img.ID = newID()
	if _, err := s.db.Exec(`INSERT INTO images (id, mime, name, data, created_at) VALUES (?,?,?,?,?)`,
		img.ID, img.Mime, img.Name, img.Data, fmtTime(time.Now().UTC())); err != nil {
		return "", fmt.Errorf("blogapp: put image: %w", err)
	}
	return img.ID, nil
}

func (s *Store) Image(id string) (*Image, error) {
	if !textsafe.Storable(id) {
		return nil, ErrNotStorable
	}
	var img Image
	err := s.db.QueryRow(`SELECT id, mime, name, data FROM images WHERE id=?`, id).Scan(&img.ID, &img.Mime, &img.Name, &img.Data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("blogapp: image: %w", err)
	}
	return &img, nil
}

func (s *Store) uniqueSlug(explicit, title, excludeID string) (string, error) {
	base := TagSlug(explicit)
	if base == "" {
		base = TagSlug(title)
	}
	if base == "" {
		base = "post"
	}
	candidate := base
	for n := 2; ; n++ {
		var owner string
		err := s.db.QueryRow(`SELECT id FROM posts WHERE slug=?`, candidate).Scan(&owner)
		switch {
		case errors.Is(err, sql.ErrNoRows), owner == excludeID && err == nil:
			return candidate, nil
		case err != nil:
			return "", fmt.Errorf("blogapp: checking slug: %w", err)
		}
		candidate = fmt.Sprintf("%s-%d", base, n)
	}
}

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("blogapp: crypto/rand unavailable: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

func splitTags(raw string) []string {
	var out []string
	seen := map[string]bool{}
	for _, t := range strings.Split(raw, ",") {
		t = strings.TrimSpace(t)
		if slug := TagSlug(t); t != "" && slug != "" && !seen[slug] {
			seen[slug] = true
			out = append(out, t)
		}
	}
	return out
}

func joinTags(tags []string) string { return strings.Join(tags, ", ") }

func fmtTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func parseTime(raw string) time.Time {
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}
	}
	return t.UTC()
}
