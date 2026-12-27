package genui

import "slices"

type PropType string

const (
	PropString     PropType = "string"
	PropInt        PropType = "int"
	PropNumber     PropType = "number"
	PropStrings    PropType = "strings"
	PropRows       PropType = "rows"
	MaxStringRunes          = 500
	MaxArrayLen             = 64
	MaxRowLen               = 64
)

type PropSpec struct {
	Name     string
	Type     PropType
	Required bool
	Enum     []string
	Min, Max *float64
}

type ComponentSpec struct {
	Name            string
	Props           []PropSpec
	AcceptsChildren bool
	CarriesAction   bool
}

type Registry struct {
	byName map[string]ComponentSpec
	order  []string
}

func DefaultRegistry() Registry {
	specs := []ComponentSpec{
		{Name: "Stack", AcceptsChildren: true, Props: []PropSpec{
			{Name: "gap", Type: PropString, Required: true, Enum: []string{"sm", "md", "lg"}},
			{Name: "direction", Type: PropString, Required: true, Enum: []string{"row", "column"}},
		}},
		{Name: "Card", AcceptsChildren: true, Props: []PropSpec{{Name: "title", Type: PropString}}},
		{Name: "Heading", Props: []PropSpec{
			{Name: "text", Type: PropString, Required: true},
			{Name: "level", Type: PropInt, Required: true, Min: new(1.0), Max: new(3.0)},
		}},
		{Name: "Text", Props: []PropSpec{
			{Name: "text", Type: PropString, Required: true},
			{Name: "tone", Type: PropString, Enum: []string{"default", "muted"}},
		}},
		{Name: "Stat", Props: []PropSpec{
			{Name: "label", Type: PropString, Required: true},
			{Name: "value", Type: PropString, Required: true},
			{Name: "delta", Type: PropNumber},
		}},
		{Name: "Badge", Props: []PropSpec{
			{Name: "label", Type: PropString, Required: true},
			{Name: "tone", Type: PropString, Enum: []string{"neutral", "good", "warn", "bad"}},
		}},
		{Name: "Table", Props: []PropSpec{
			{Name: "columns", Type: PropStrings, Required: true},
			{Name: "rows", Type: PropRows, Required: true},
		}},
		{Name: "Button", CarriesAction: true, Props: []PropSpec{
			{Name: "label", Type: PropString, Required: true},
			{Name: "variant", Type: PropString, Enum: []string{"primary", "default"}},
		}},
	}
	byName, order := make(map[string]ComponentSpec, len(specs)), make([]string, len(specs))
	for i, s := range specs {
		byName[s.Name], order[i] = s, s.Name
	}
	return Registry{byName: byName, order: order}
}

func (r Registry) Lookup(name string) (ComponentSpec, bool) {
	spec, ok := r.byName[name]
	return spec, ok
}
func (r Registry) Names() []string { return slices.Clone(r.order) }
