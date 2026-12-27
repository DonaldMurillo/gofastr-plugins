package formbuilder

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

var (
	FieldTypes = []string{"text", "email", "number", "textarea", "select", "checkbox", "date"}
	nameRE     = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
)

func hasLengthRules(t string) bool { return t == "text" || t == "email" || t == "textarea" }
func hasRangeRules(t string) bool  { return t == "number" }
func hasPattern(t string) bool     { return hasLengthRules(t) }

const (
	maxFields     = 48
	maxOptions    = 32
	maxLabelLen   = 120
	maxHelpLen    = 240
	maxOptionLen  = 80
	maxPatternLen = 512
	maxRuleNumber = 1e9

	ErrBadJSON          = "E_BAD_JSON"
	ErrUnknownVersion   = "E_UNKNOWN_VERSION"
	ErrTooManyFields    = "E_TOO_MANY_FIELDS"
	ErrUnknownFieldType = "E_UNKNOWN_FIELD_TYPE"
	ErrEmptyName        = "E_EMPTY_NAME"
	ErrInvalidName      = "E_INVALID_NAME"
	ErrDuplicateName    = "E_DUPLICATE_NAME"
	ErrLabelTooLong     = "E_LABEL_TOO_LONG"
	ErrHelpTooLong      = "E_HELP_TOO_LONG"
	ErrMarkup           = "E_MARKUP"
	ErrBadSelect        = "E_BAD_SELECT"
	ErrBadRule          = "E_BAD_RULE"
)

type SchemaError struct {
	Code, Message string
}

func (e *SchemaError) Error() string { return e.Message }
func schemaErr(code, format string, args ...any) *SchemaError {
	return &SchemaError{Code: code, Message: fmt.Sprintf(format, args...)}
}

type Doc struct {
	Version string  `json:"version"`
	Fields  []Field `json:"fields"`
}

type Field struct {
	Type     string   `json:"type"`
	Name     string   `json:"name"`
	Label    string   `json:"label"`
	Required bool     `json:"required"`
	Help     string   `json:"help"`
	Options  []string `json:"options,omitempty"`
	Rules    Rules    `json:"rules,omitempty"`
}

type Rules struct {
	MinLength *float64 `json:"minLength,omitempty"`
	MaxLength *float64 `json:"maxLength,omitempty"`
	Min       *float64 `json:"min,omitempty"`
	Max       *float64 `json:"max,omitempty"`
	Pattern   string   `json:"pattern,omitempty"`
}

func (d Doc) RuleCount() int {
	n := 0
	for i := range d.Fields {
		f := &d.Fields[i]
		for _, ok := range []bool{f.Required, f.Rules.MinLength != nil, f.Rules.MaxLength != nil, f.Rules.Min != nil, f.Rules.Max != nil, f.Rules.Pattern != ""} {
			if ok {
				n++
			}
		}
	}
	return n
}

func ValidateDoc(d *Doc) error {
	if d.Version == "" {
		d.Version = SchemaVersion
	} else if d.Version != SchemaVersion {
		return schemaErr(ErrUnknownVersion, "doc version %q is not %q — this plugin cannot safely interpret it", d.Version, SchemaVersion)
	}
	if len(d.Fields) > maxFields {
		return schemaErr(ErrTooManyFields, "doc has %d fields; the ceiling is %d", len(d.Fields), maxFields)
	}
	seen := make(map[string]bool, len(d.Fields))
	for i := range d.Fields {
		f := &d.Fields[i]
		if !slices.Contains(FieldTypes, f.Type) {
			return schemaErr(ErrUnknownFieldType, "field %d: unknown type %q (known: %s)", i+1, f.Type, strings.Join(FieldTypes, ", "))
		}
		if f.Name == "" {
			return schemaErr(ErrEmptyName, "field %d (%s): name is empty", i+1, f.Type)
		}
		if !nameRE.MatchString(f.Name) {
			return schemaErr(ErrInvalidName, "field %d: %q is not a valid field identifier (lowercase letter, then a–z 0–9 _, max 40)", i+1, f.Name)
		}
		if seen[f.Name] {
			return schemaErr(ErrDuplicateName, "duplicate field name: %s", f.Name)
		}
		seen[f.Name] = true
		if f.Label == "" {
			f.Label = f.Name
		}
		if utf8.RuneCountInString(f.Label) > maxLabelLen {
			return schemaErr(ErrLabelTooLong, "field %s: label longer than %d runes", f.Name, maxLabelLen)
		}
		if utf8.RuneCountInString(f.Help) > maxHelpLen {
			return schemaErr(ErrHelpTooLong, "field %s: help text longer than %d runes", f.Name, maxHelpLen)
		}
		if strings.Contains(f.Label, "<") || strings.Contains(f.Help, "<") {
			return schemaErr(ErrMarkup, "field %s: label/help must be plain text — the schema is data only", f.Name)
		}
		if err := validateOptions(f); err != nil {
			return err
		}
		if err := validateRules(f); err != nil {
			return err
		}
	}
	return nil
}

func validateOptions(f *Field) error {
	if f.Type != "select" {
		if len(f.Options) > 0 {
			return schemaErr(ErrBadSelect, "field %s: only select fields carry options", f.Name)
		}
		return nil
	}
	if len(f.Options) == 0 {
		return schemaErr(ErrBadSelect, "field %s: a select needs at least one option", f.Name)
	}
	if len(f.Options) > maxOptions {
		return schemaErr(ErrBadSelect, "field %s: %d options exceeds the ceiling of %d", f.Name, len(f.Options), maxOptions)
	}
	seen := make(map[string]bool, len(f.Options))
	for _, o := range f.Options {
		switch {
		case o == "":
			return schemaErr(ErrBadSelect, "field %s: empty option", f.Name)
		case utf8.RuneCountInString(o) > maxOptionLen:
			return schemaErr(ErrBadSelect, "field %s: option longer than %d runes", f.Name, maxOptionLen)
		case strings.Contains(o, "<"):
			return schemaErr(ErrMarkup, "field %s: options must be plain text — the schema is data only", f.Name)
		case seen[o]:
			return schemaErr(ErrBadSelect, "field %s: duplicate option %q", f.Name, o)
		}
		seen[o] = true
	}
	return nil
}

func validateRules(f *Field) error {
	r := f.Rules
	if !hasLengthRules(f.Type) && (r.MinLength != nil || r.MaxLength != nil) {
		return schemaErr(ErrBadRule, "field %s: length rules apply to text-like fields, not %s", f.Name, f.Type)
	}
	if !hasRangeRules(f.Type) && (r.Min != nil || r.Max != nil) {
		return schemaErr(ErrBadRule, "field %s: min/max value rules apply to number fields, not %s", f.Name, f.Type)
	}
	if !hasPattern(f.Type) && r.Pattern != "" {
		return schemaErr(ErrBadRule, "field %s: pattern rules apply to text-like fields, not %s", f.Name, f.Type)
	}
	for _, b := range []struct {
		what string
		v    *float64
	}{{"minLength", r.MinLength}, {"maxLength", r.MaxLength}, {"min", r.Min}, {"max", r.Max}} {
		if b.v == nil {
			continue
		}
		if *b.v < 0 || *b.v > maxRuleNumber {
			return schemaErr(ErrBadRule, "field %s: %s %v is out of range", f.Name, b.what, *b.v)
		}
		if *b.v != float64(int64(*b.v)) {
			return schemaErr(ErrBadRule, "field %s: %s must be a whole number, got %v", f.Name, b.what, *b.v)
		}
	}
	if r.MinLength != nil && r.MaxLength != nil && *r.MinLength > *r.MaxLength {
		return schemaErr(ErrBadRule, "field %s: minLength %v exceeds maxLength %v", f.Name, *r.MinLength, *r.MaxLength)
	}
	if r.Min != nil && r.Max != nil && *r.Min > *r.Max {
		return schemaErr(ErrBadRule, "field %s: min %v exceeds max %v", f.Name, *r.Min, *r.Max)
	}
	if r.Pattern != "" {
		if len(r.Pattern) > maxPatternLen {
			return schemaErr(ErrBadRule, "field %s: pattern longer than %d bytes", f.Name, maxPatternLen)
		}
		if _, err := regexp.Compile(r.Pattern); err != nil {
			return schemaErr(ErrBadRule, "field %s: pattern does not compile: %v", f.Name, err)
		}
	}
	return nil
}
