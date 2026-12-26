package geomap

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	defaultGeocodeEndpoint = "https://nominatim.openstreetmap.org/search"
	geocodeMinInterval     = time.Second
	geocodeMaxWait         = 3 * time.Second
	geocodeTimeout         = 6 * time.Second
	geocodeCacheTTL        = 10 * time.Minute
	geocodeCacheMax        = 512
	geocodeMaxQuery        = 200
	geocodeMaxResponse     = 1 << 20
	geocodeLimit           = 5
)

var errGeocodeBusy = errors.New("geomap: geocoder busy")

type GeocodeResult struct {
	Label string  `json:"label"`
	Lat   float64 `json:"lat"`
	Lng   float64 `json:"lng"`
}

type Geocoder func(ctx context.Context, query string) ([]GeocodeResult, error)

type geoCacheEntry struct {
	results []GeocodeResult
	expires time.Time
}

func WithSearch() Option { return func(p *Plugin) { p.searchEnabled = true } }
func WithGeocoder(fn Geocoder) Option {
	return func(p *Plugin) {
		if fn != nil {
			p.geocoder, p.searchEnabled = fn, true
		}
	}
}
func WithGeocodeEndpoint(endpoint string) Option {
	return func(p *Plugin) {
		if endpoint != "" {
			p.geocodeEndpoint, p.searchEnabled = endpoint, true
		}
	}
}
func WithGeocodeUserAgent(ua string) Option {
	return func(p *Plugin) {
		if ua != "" {
			p.geocodeUA, p.searchEnabled = ua, true
		}
	}
}

func (p *Plugin) initSearch() {
	if !p.searchEnabled {
		return
	}
	if p.geocodeEndpoint == "" {
		p.geocodeEndpoint = defaultGeocodeEndpoint
	}
	if p.geocodeUA == "" {
		p.geocodeUA = "gofastr-plugins-geomap/" + Version + " (+https://github.com/DonaldMurillo/gofastr-plugins)"
	}
	if p.geocodeClient == nil {
		p.geocodeClient = &http.Client{Timeout: geocodeTimeout}
	}
	if p.geocoder == nil {
		p.geocoder = p.nominatimGeocode
	}
	if p.geoCache == nil {
		p.geoCache = make(map[string]geoCacheEntry)
	}
	if !slices.Contains(p.capabilities, CapGeocode) {
		p.capabilities = append(p.capabilities, CapGeocode)
	}
	p.defaultConfig.SearchURL = GeocodeURL
}

func (p *Plugin) handleGeocode(w http.ResponseWriter, r *http.Request) {
	if !p.allow(r, CapGeocode) {
		writeJSONError(w, http.StatusForbidden, "E_CAPABILITY_DENIED", "")
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSONError(w, http.StatusBadRequest, "E_BAD_REQUEST", "missing q")
		return
	}
	if len(q) > geocodeMaxQuery {
		q = q[:geocodeMaxQuery]
	}
	if cached, ok := p.geocodeCacheGet(q); ok {
		writeJSON(w, http.StatusOK, map[string]any{"results": cached})
		return
	}
	results, err := p.geocoder(r.Context(), q)
	if err != nil {
		switch {
		case errors.Is(err, errGeocodeBusy):
			w.Header().Set("Retry-After", "1")
			writeJSONError(w, http.StatusTooManyRequests, "E_RATE_LIMITED", "geocoder rate limit")
		case errors.Is(err, context.Canceled):
		default:
			writeJSONError(w, http.StatusBadGateway, "E_GEOCODE", err.Error())
		}
		return
	}
	if results == nil {
		results = []GeocodeResult{}
	}
	if len(results) > geocodeLimit {
		results = results[:geocodeLimit]
	}
	p.geocodeCachePut(q, results)
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (p *Plugin) geocodeCacheGet(q string) ([]GeocodeResult, bool) {
	p.geoMu.Lock()
	defer p.geoMu.Unlock()
	e, ok := p.geoCache[strings.ToLower(q)]
	if !ok || time.Now().After(e.expires) {
		return nil, false
	}
	return e.results, true
}

func (p *Plugin) geocodeCachePut(q string, results []GeocodeResult) {
	p.geoMu.Lock()
	defer p.geoMu.Unlock()
	if p.geoCache == nil || len(p.geoCache) >= geocodeCacheMax {
		p.geoCache = make(map[string]geoCacheEntry, geocodeCacheMax)
	}
	p.geoCache[strings.ToLower(q)] = geoCacheEntry{results: results, expires: time.Now().Add(geocodeCacheTTL)}
}

func (p *Plugin) reserveUpstreamSlot(ctx context.Context) error {
	p.geoMu.Lock()
	now := time.Now()
	slot := p.geoNext
	if slot.Before(now) {
		slot = now
	}
	wait := slot.Sub(now)
	if wait > geocodeMaxWait {
		p.geoMu.Unlock()
		return errGeocodeBusy
	}
	p.geoNext = slot.Add(geocodeMinInterval)
	p.geoMu.Unlock()
	if wait <= 0 {
		return nil
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *Plugin) nominatimGeocode(ctx context.Context, query string) ([]GeocodeResult, error) {
	if err := p.reserveUpstreamSlot(ctx); err != nil {
		return nil, err
	}
	endpoint, err := url.Parse(p.geocodeEndpoint)
	if err != nil {
		return nil, err
	}
	q := endpoint.Query()
	q.Set("q", query)
	q.Set("format", "jsonv2")
	q.Set("limit", strconv.Itoa(geocodeLimit))
	q.Set("addressdetails", "0")
	endpoint.RawQuery = q.Encode()

	ctx, cancel := context.WithTimeout(ctx, geocodeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", p.geocodeUA)
	req.Header.Set("Accept", "application/json")

	res, err := p.geocodeClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New("geocoder upstream status " + strconv.Itoa(res.StatusCode))
	}
	var raw []struct {
		DisplayName string `json:"display_name"`
		Name        string `json:"name"`
		Lat         string `json:"lat"`
		Lon         string `json:"lon"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, geocodeMaxResponse)).Decode(&raw); err != nil {
		return nil, err
	}
	out := make([]GeocodeResult, 0, len(raw))
	for _, r := range raw {
		lat, errLat := strconv.ParseFloat(r.Lat, 64)
		lng, errLng := strconv.ParseFloat(r.Lon, 64)
		if errLat != nil || errLng != nil {
			continue
		}
		label := r.DisplayName
		if label == "" {
			label = r.Name
		}
		if label == "" {
			label = query
		}
		out = append(out, GeocodeResult{Label: label, Lat: lat, Lng: lng})
	}
	return out, nil
}
