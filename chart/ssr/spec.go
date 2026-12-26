// Package ssr renders a chart-v1 spec to a standalone deterministic SVG in pure Go.
package ssr

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
)

const (
	SchemaVersion = "chart-v1"
	MaxPoints     = 10000
	MaxSeries     = 12
	TypeLine      = "line"
	TypeBar       = "bar"
	TypeArea      = "area"
	TypeScatter   = "scatter"

	maxTextRunes   = 200
	defaultWidth   = 720.0
	defaultHeight  = 420.0
	minWidth       = 200.0
	maxWidth       = 1200.0
	minHeight      = 120.0
	maxHeight      = 900.0
	defaultTicks   = 10
	minTicks, maxT = 2, 20
)

type Point struct {
	X *float64 `json:"x"`
	Y *float64 `json:"y"`
}

type Series struct {
	Name   string  `json:"name"`
	Points []Point `json:"points"`
}

type Axis struct {
	Label     string `json:"label"`
	TickCount *int   `json:"tickCount"`
}

type Axes struct {
	X Axis `json:"x"`
	Y Axis `json:"y"`
}

type Options struct {
	Legend *bool    `json:"legend,omitempty"`
	Width  *float64 `json:"width,omitempty"`
	Height *float64 `json:"height,omitempty"`
}

type Spec struct {
	SchemaVersion string   `json:"schemaVersion"`
	Type          string   `json:"type"`
	Title         string   `json:"title"`
	Series        []Series `json:"series"`
	Axes          Axes     `json:"axes"`
	Options       Options  `json:"options"`
}

func ParseSpec(raw []byte) (Spec, error) {
	var s Spec
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&s); err != nil {
		return Spec{}, fmt.Errorf("ssr: invalid spec JSON: %w", err)
	}
	return Normalize(s)
}

func Normalize(s Spec) (Spec, error) {
	if s.SchemaVersion == "" {
		s.SchemaVersion = SchemaVersion
	}
	if s.SchemaVersion != SchemaVersion {
		return Spec{}, fmt.Errorf("ssr: unknown schemaVersion %q (want %q)", s.SchemaVersion, SchemaVersion)
	}
	switch s.Type {
	case TypeLine, TypeBar, TypeArea, TypeScatter:
	default:
		return Spec{}, fmt.Errorf("ssr: unknown chart type %q (want line|bar|area|scatter)", s.Type)
	}
	if len(s.Series) == 0 {
		return Spec{}, fmt.Errorf("ssr: chart has no series")
	}
	if len(s.Series) > MaxSeries {
		return Spec{}, fmt.Errorf("ssr: %d series exceeds the %d-series cap", len(s.Series), MaxSeries)
	}
	total := 0
	for i := range s.Series {
		if s.Series[i].Name == "" {
			s.Series[i].Name = fmt.Sprintf("series %d", i+1)
		}
		if len(s.Series[i].Name) > maxTextRunes {
			return Spec{}, fmt.Errorf("ssr: series %d name exceeds %d characters", i+1, maxTextRunes)
		}
		for j, p := range s.Series[i].Points {
			if p.X == nil || p.Y == nil {
				return Spec{}, fmt.Errorf("ssr: series %q point %d: x and y are both required", s.Series[i].Name, j)
			}
			if math.IsNaN(*p.X) || math.IsInf(*p.X, 0) || math.IsNaN(*p.Y) || math.IsInf(*p.Y, 0) {
				return Spec{}, fmt.Errorf("ssr: series %q point %d: coordinates must be finite", s.Series[i].Name, j)
			}
		}
		total += len(s.Series[i].Points)
	}
	if total > MaxPoints {
		return Spec{}, fmt.Errorf("ssr: %d total points exceeds the %d-point cap", total, MaxPoints)
	}
	for _, f := range []struct {
		label, val string
	}{{"title", s.Title}, {"x-axis label", s.Axes.X.Label}, {"y-axis label", s.Axes.Y.Label}} {
		if len(f.val) > maxTextRunes {
			return Spec{}, fmt.Errorf("ssr: %s exceeds %d characters", f.label, maxTextRunes)
		}
	}
	s.Axes.X.TickCount = clampTickCount(s.Axes.X.TickCount)
	s.Axes.Y.TickCount = clampTickCount(s.Axes.Y.TickCount)
	if s.Options.Legend == nil {
		s.Options.Legend = new(true)
	}
	var err error
	if s.Options.Width, err = normalizeDim(s.Options.Width, "width", defaultWidth, minWidth, maxWidth); err != nil {
		return Spec{}, err
	}
	if s.Options.Height, err = normalizeDim(s.Options.Height, "height", defaultHeight, minHeight, maxHeight); err != nil {
		return Spec{}, err
	}
	return s, nil
}

func normalizeDim(p *float64, name string, def, lo, hi float64) (*float64, error) {
	if p == nil {
		return new(def), nil
	}
	if *p < lo || *p > hi {
		return nil, fmt.Errorf("ssr: %s %g outside [%g, %g]", name, *p, lo, hi)
	}
	return p, nil
}

func clampTickCount(n *int) *int {
	if n == nil {
		return new(defaultTicks)
	}
	if *n < minTicks {
		return new(minTicks)
	}
	if *n > maxT {
		return new(maxT)
	}
	return n
}

func Extents(s Spec) (x, y [2]float64) {
	has := false
	var x0, x1, y0, y1 float64
	for _, ser := range s.Series {
		for _, p := range ser.Points {
			if !has {
				x0, x1, y0, y1, has = *p.X, *p.X, *p.Y, *p.Y, true
				continue
			}
			x0, x1 = math.Min(x0, *p.X), math.Max(x1, *p.X)
			y0, y1 = math.Min(y0, *p.Y), math.Max(y1, *p.Y)
		}
	}
	if !has {
		return [2]float64{0, 1}, [2]float64{0, 1}
	}
	if s.Type == TypeBar || s.Type == TypeArea {
		y0, y1 = math.Min(y0, 0), math.Max(y1, 0)
	}
	if x1 <= x0 {
		x0, x1 = x0-1, x0+1
	}
	if y1 <= y0 {
		y0, y1 = y0-1, y0+1
	}
	if s.Type == TypeBar {
		if g := minXGap(s); !math.IsInf(g, 1) {
			x0, x1 = x0-0.4*g, x1+0.4*g
		}
	}
	return [2]float64{x0, x1}, [2]float64{y0, y1}
}

func minXGap(s Spec) float64 {
	var xs []float64
	for _, ser := range s.Series {
		for _, p := range ser.Points {
			xs = append(xs, *p.X)
		}
	}
	sort.Float64s(xs)
	minGap := math.Inf(1)
	for i := 1; i < len(xs); i++ {
		if g := xs[i] - xs[i-1]; g > 0 && g < minGap {
			minGap = g
		}
	}
	return minGap
}
