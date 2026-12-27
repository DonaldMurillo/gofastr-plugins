package genui

import (
	"context"
	"strings"
)

// Composer produces a composition for a prompt host-side.
type Composer interface {
	Compose(ctx context.Context, prompt string, r Registry) (Composition, error)
}

// FixtureComposer is the deterministic offline default composer.
type FixtureComposer struct{}

var fixtures = []struct {
	keywords []string
	build    func() Composition
}{
	{[]string{"revenue", "q3", "dashboard", "quarter"}, fixtureDashboard},
	{[]string{"table", "compare", "comparison", "plans", "pricing"}, fixtureComparisonTable},
	{[]string{"status", "health", "systems", "incident"}, fixtureStatus},
}

func (FixtureComposer) Compose(_ context.Context, prompt string, _ Registry) (Composition, error) {
	norm := strings.Join(strings.Fields(strings.ToLower(prompt)), " ")
	for _, f := range fixtures {
		for _, kw := range f.keywords {
			if strings.Contains(norm, kw) {
				return f.build(), nil
			}
		}
	}
	return fixtureFallback(), nil
}

func fixtureDashboard() Composition {
	return Composition{
		SchemaVersion: SchemaVersion,
		Root: &Node{
			Component: "Stack", Props: map[string]any{"gap": "lg", "direction": "column"},
			Children: []Node{
				{Component: "Heading", Props: map[string]any{"text": "Q3 revenue", "level": 2}},
				{Component: "Stat", Props: map[string]any{"label": "Revenue", "value": "$1.2M", "delta": 12.5}},
				{Component: "Stat", Props: map[string]any{"label": "Costs", "value": "$410K", "delta": -3.2}},
				{Component: "Button", Props: map[string]any{"label": "Export", "variant": "primary"}, Action: "export"},
			},
		},
	}
}

func fixtureComparisonTable() Composition {
	return Composition{
		SchemaVersion: SchemaVersion,
		Root: &Node{
			Component: "Stack", Props: map[string]any{"gap": "md", "direction": "column"},
			Children: []Node{
				{Component: "Heading", Props: map[string]any{"text": "Plan comparison", "level": 2}},
				{Component: "Table", Props: map[string]any{
					"columns": []any{"Plan", "Price", "Seats"},
					"rows":    []any{[]any{"Starter", "$9", "1"}, []any{"Team", "$29", "10"}, []any{"Scale", "$99", "50"}},
				}},
				{Component: "Badge", Props: map[string]any{"label": "Best value: Team", "tone": "good"}},
			},
		},
	}
}

func fixtureStatus() Composition {
	return Composition{
		SchemaVersion: SchemaVersion,
		Root: &Node{
			Component: "Card", Props: map[string]any{"title": "Status"},
			Children: []Node{
				{Component: "Badge", Props: map[string]any{"label": "All systems normal", "tone": "good"}},
				{Component: "Text", Props: map[string]any{"text": "Last check ran 30 seconds ago across 4 regions.", "tone": "muted"}},
			},
		},
	}
}

func fixtureFallback() Composition {
	return Composition{
		SchemaVersion: SchemaVersion,
		Root: &Node{
			Component: "Card", Props: map[string]any{"title": "Not understood"},
			Children: []Node{
				{Component: "Text", Props: map[string]any{"text": "I did not understand that. Ask for a dashboard, a comparison table, or a status card."}},
			},
		},
	}
}
