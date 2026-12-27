package ssr

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/DonaldMurillo/gofastr/core/render"
)

var updateGoldens = os.Getenv("UPDATE") == "1"

func pts(xy ...float64) []Point {
	out := make([]Point, 0, len(xy)/2)
	for i := 0; i+1 < len(xy); i += 2 {
		out = append(out, Point{X: new(xy[i]), Y: new(xy[i+1])})
	}
	return out
}

func specFor(t *testing.T, s Spec) Spec {
	t.Helper()
	n, err := Normalize(s)
	if err != nil {
		t.Fatalf("Normalize: %v", err)
	}
	return n
}

var goldenSpecs = map[string]Spec{
	"line-awkward": {
		Type: TypeLine, SchemaVersion: SchemaVersion, Title: "Signups by week",
		Axes: Axes{X: Axis{Label: "week"}, Y: Axis{Label: "signups"}},
		Series: []Series{
			{Name: "Alpha", Points: pts(0, 1, 1, 3, 2, 2, 3, 5, 4, 4, 5, 6, 6, 7)},
			{Name: "Beta", Points: pts(0, 0.5, 1, 1.5, 2, 1, 3, 2.5, 4, 2, 5, 3.5, 6, 4)},
		},
	},
	"bar-fractional": {
		Type: TypeBar, Axes: Axes{X: Axis{Label: "bucket"}, Y: Axis{Label: "rate"}},
		Series: []Series{{Name: "hit rate", Points: pts(0, 0.1, 1, 0.35, 2, 0.5, 3, 0.42, 4, 0.9, 5, 1)}},
	},
	"area-negative": {
		Type: TypeArea, Title: "Drift",
		Series: []Series{{Name: "delta", Points: pts(-3, -3.5, -2, -1, -1, 0.5, 0, 2.2, 1, -0.4, 2, 3.5, 3, 1)}},
	},
	"scatter-millions": {
		Type: TypeScatter, Axes: Axes{Y: Axis{Label: "requests"}},
		Series: []Series{
			{Name: "rps", Points: pts(0, 0, 1, 120000, 2, 480000, 3, 760000, 4, 1000000)},
			{Name: "errors", Points: pts(0, 0, 1, 9000, 2, 41000, 3, 300000, 4, 640000)},
		},
	},
	"hostile-labels": {
		Type: TypeScatter, Title: `T"tle <script>alert(1)</script> & </title>`,
		Axes: Axes{X: Axis{Label: `x" on_load="boom`}, Y: Axis{Label: `y<&>'`}},
		Series: []Series{
			{Name: `<script>alert("name")</script> 'q'`, Points: pts(0, 0, 1, 1)},
			{Name: `b & c <b>`, Points: pts(0, 1, 1, 0)},
		},
	},
	"line-no-legend": {
		Type: TypeLine, Axes: Axes{X: Axis{TickCount: new(5)}, Y: Axis{TickCount: new(4)}},
		Options: Options{Legend: new(false), Width: new(480.0), Height: new(320.0)},
		Series:  []Series{{Name: "solo", Points: pts(0, 2, 1, 3, 2, 3.5)}},
	},
}

func TestGoldenRenders(t *testing.T) {
	for name, spec := range goldenSpecs {
		t.Run(name, func(t *testing.T) {
			out := string(Render(specFor(t, spec)))
			golden := filepath.Join("testdata", name+".golden.svg")
			if updateGoldens {
				if err := os.WriteFile(golden, []byte(out), 0o644); err != nil {
					t.Fatalf("writing golden: %v", err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("reading golden: %v", err)
			}
			if out != string(want) {
				t.Errorf("render drift for %s: want %d bytes, got %d bytes", name, len(want), len(out))
			}
		})
	}
}

func TestRenderDeterministic(t *testing.T) {
	s := specFor(t, goldenSpecs["line-awkward"])
	if Render(s) != Render(s) {
		t.Fatal("Render is not deterministic")
	}
}

func TestRenderEscapesUserData(t *testing.T) {
	out := string(Render(specFor(t, goldenSpecs["hostile-labels"])))
	for _, needle := range []string{"<script", `on_load="`, "javascript:"} {
		if strings.Contains(out, needle) {
			t.Errorf("unescaped %q leaked", needle)
		}
	}
	if strings.Count(out, "<title>") != 1 || strings.Count(out, "</title>") != 1 {
		t.Error("hostile title broke out of <title>")
	}
	for _, want := range []string{"&lt;script&gt;", "&amp;", "&quot;", "&#39;"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing escaped entity %s", want)
		}
	}
}

func TestRenderAgreementHooks(t *testing.T) {
	out := string(Render(specFor(t, goldenSpecs["line-awkward"])))
	for _, want := range []string{`data-axis="x"`, `data-axis="y"`, `data-domain-y="0.5,7"`, `data-series="Alpha"`, `data-series="Beta"`, `data-legend-item`, `data-domain-x="0,6"`, `>0.0</text>`, `>7.0</text>`} {
		if !strings.Contains(out, want) {
			t.Errorf("agreement hook missing: %q", want)
		}
	}
}

func TestRenderJSONRoundTrip(t *testing.T) {
	out, err := RenderJSON([]byte(`{"type":"line","series":[{"name":"a","points":[{"x":0,"y":0},{"x":1,"y":1}]}]}`))
	if err != nil || !strings.Contains(string(out), "gofastr-chart-svg") {
		t.Fatalf("RenderJSON: err=%v out=%s", err, out)
	}
	if _, err := RenderJSON([]byte(`{"type":"nope"}`)); err == nil {
		t.Error("RenderJSON accepted invalid spec")
	}
}

func TestNormalizeRejects(t *testing.T) {
	tooMany := make([]Series, MaxSeries+1)
	for i := range tooMany {
		tooMany[i] = Series{Points: pts(0, 0)}
	}
	inf := math.Inf(1)
	cases := map[string]Spec{
		"unknown type":    {Type: "pie", Series: []Series{{Points: pts(0, 0)}}},
		"no series":       {Type: TypeLine},
		"bad schema":      {SchemaVersion: "chart-v2", Type: TypeLine, Series: []Series{{Points: pts(0, 0)}}},
		"missing y":       {Type: TypeLine, Series: []Series{{Points: []Point{{X: new(0.0)}}}}},
		"too many series": {Type: TypeLine, Series: tooMany},
		"non-finite":      {Type: TypeLine, Series: []Series{{Points: []Point{{X: new(0.0), Y: &inf}}}}},
		"too long name":   {Type: TypeLine, Series: []Series{{Name: strings.Repeat("n", 201), Points: pts(0, 0)}}},
	}
	for name, s := range cases {
		if _, err := Normalize(s); err == nil {
			t.Errorf("Normalize accepted %s", name)
		}
	}
}

func TestNormalizePointCap(t *testing.T) {
	big := make([]Point, MaxPoints+1)
	for i := range big {
		big[i] = Point{X: new(float64(i)), Y: new(float64(i))}
	}
	if _, err := Normalize(Spec{Type: TypeLine, Series: []Series{{Name: "big", Points: big}}}); err == nil {
		t.Error("Normalize accepted more than MaxPoints")
	}
}

func TestNormalizeDefaults(t *testing.T) {
	s, err := Normalize(Spec{Type: TypeBar, Series: []Series{{Points: pts(1, 2)}}})
	if err != nil || s.SchemaVersion != SchemaVersion || s.Series[0].Name != "series 1" ||
		*s.Axes.X.TickCount != 10 || *s.Axes.Y.TickCount != 10 || !*s.Options.Legend || *s.Options.Width != 720 || *s.Options.Height != 420 {
		t.Fatalf("unexpected defaults: %+v err=%v", s, err)
	}
	s.Axes.Y.TickCount = new(99)
	if n2, err := Normalize(s); err != nil || *n2.Axes.Y.TickCount != 20 {
		t.Errorf("tickCount clamp: %v %d", err, *n2.Axes.Y.TickCount)
	}
}

func TestExtentsRules(t *testing.T) {
	s := specFor(t, Spec{Type: TypeBar, Series: []Series{{Points: pts(0, 2, 1, 5)}}})
	if _, y := Extents(s); y != [2]float64{0, 5} {
		t.Errorf("bar y=%v", y)
	}
	s.Type = TypeLine
	s, _ = Normalize(s)
	if _, y := Extents(s); y != [2]float64{2, 5} {
		t.Errorf("line y=%v", y)
	}
	if _, y := Extents(specFor(t, Spec{Type: TypeBar, Series: []Series{{Points: pts(0, -4, 1, -1)}}})); y != [2]float64{-4, 0} {
		t.Errorf("neg bar y=%v", y)
	}
	if x, y := Extents(specFor(t, Spec{Type: TypeLine, Series: []Series{{Points: pts(3, 3)}}})); x != [2]float64{2, 4} || y != [2]float64{2, 4} {
		t.Errorf("degenerate=%v %v", x, y)
	}
	if x, y := Extents(specFor(t, Spec{Type: TypeScatter, Series: []Series{{}}})); x != [2]float64{0, 1} || y != [2]float64{0, 1} {
		t.Errorf("empty=%v %v", x, y)
	}
}

func TestTickLabelsPresentInEveryGolden(t *testing.T) {
	for name, spec := range goldenSpecs {
		out := string(Render(specFor(t, spec)))
		if !strings.Contains(out, `data-axis="x"`) || !strings.Contains(out, `data-axis="y"`) || !strings.Contains(out, `gofastr-chart-tick-label`) {
			t.Errorf("%s: missing axes or tick labels", name)
		}
	}
}

func TestTicksMatchD3GroundTruth(t *testing.T) {
	raw, err := os.ReadFile("testdata/d3ticks.json")
	if err != nil {
		t.Fatalf("reading ground truth: %v", err)
	}
	var cases []struct {
		Start, Stop, Count float64
		Step               *float64
		Ticks              []float64
		Labels             []string
	}
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) < 1000 {
		t.Fatalf("parsing ground truth: len=%d err=%v", len(cases), err)
	}
	for i, c := range cases {
		got := Ticks(c.Start, c.Stop, c.Count)
		if !slices.Equal(got, c.Ticks) {
			t.Fatalf("case %d ticks(%g,%g,%g)=%v want %v", i, c.Start, c.Stop, c.Count, got, c.Ticks)
		}
		if c.Step != nil {
			if s := TickStep(c.Start, c.Stop, c.Count); s != *c.Step {
				t.Fatalf("case %d tickStep=%g want %g", i, s, *c.Step)
			}
		}
		if c.Labels != nil {
			p := tickStepLabelPrecision(TickStep(c.Start, c.Stop, c.Count))
			var labels []string
			for _, v := range got {
				labels = append(labels, FormatFloatFixed(v, p))
			}
			if !reflect.DeepEqual(labels, c.Labels) {
				t.Fatalf("case %d labels=%q want %q", i, labels, c.Labels)
			}
		}
	}
}

func TestTicksAwkwardRanges(t *testing.T) {
	for _, c := range []struct {
		domain [2]float64
		want   []string
	}{
		{[2]float64{0, 7}, []string{"0.0", "0.5", "1.0", "1.5", "2.0", "2.5", "3.0", "3.5", "4.0", "4.5", "5.0", "5.5", "6.0", "6.5", "7.0"}},
		{[2]float64{0, 1}, []string{"0.0", "0.1", "0.2", "0.3", "0.4", "0.5", "0.6", "0.7", "0.8", "0.9", "1.0"}},
		{[2]float64{-3.5, 3.5}, []string{"-3.5", "-3.0", "-2.5", "-2.0", "-1.5", "-1.0", "-0.5", "0.0", "0.5", "1.0", "1.5", "2.0", "2.5", "3.0", "3.5"}},
		{[2]float64{0, 1e6}, []string{"0", "100000", "200000", "300000", "400000", "500000", "600000", "700000", "800000", "900000", "1000000"}},
	} {
		if got := TickLabels(c.domain, 10); !slices.Equal(got, c.want) {
			t.Errorf("TickLabels(%v, 10) = %q, want %q", c.domain, got, c.want)
		}
	}
}

func TestTicksEdgeCases(t *testing.T) {
	if Ticks(0, 1, 0) != nil || Ticks(0, 1, -3) != nil || Ticks(math.NaN(), 1, 10) != nil ||
		!slices.Equal(Ticks(5, 5, 10), []float64{5}) || !slices.Equal(Ticks(0, 1, 0.6), []float64{0}) {
		t.Error("unexpected Ticks edge-case result")
	}
	fwd := Ticks(0, 7, 10)
	slices.Reverse(fwd)
	if rev := Ticks(7, 0, 10); !slices.Equal(rev, fwd) {
		t.Errorf("reversed domain=%v want %v", rev, fwd)
	}
}

func TestFormatFloatFixedMatchesJSToFixed(t *testing.T) {
	if FormatFloatFixed(math.Copysign(0, -1), 1) != "0.0" || FormatFloatFixed(2.5, 1) != "2.5" ||
		FormatFloatFixed(100000, 0) != "100000" || FormatFloatFixed(3*0.1, 1) != "0.3" {
		t.Error("FormatFloatFixed mismatch")
	}
}

func TestTickStepLabelPrecisionIsEngineIndependent(t *testing.T) {
	for _, step := range []float64{100000, 1, 0.5, 0.1, 0.2, 0.05, 0.01, 2, 5, 50, 1e-5, 1e-7} {
		if p := tickStepLabelPrecision(step); mustParseFloat(FormatFloatFixed(step, p)) != step {
			t.Errorf("precision %d does not round-trip step %v", p, step)
		}
	}
}

var _ render.HTML
