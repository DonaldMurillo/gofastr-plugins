package formbuilder

import (
	"fmt"
	"net/mail"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/DonaldMurillo/gofastr/core-ui/html"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework/headless"
	"github.com/DonaldMurillo/gofastr/framework/ui"
)

func liveInputID(name string) string { return "fb-live-" + name }

// RenderForm renders doc as a ui.Form with novalidate so server-side rules enforce submission.
func RenderForm(action string, doc Doc, values url.Values, errs ui.FieldErrors) render.HTML {
	if errs == nil {
		errs = ui.FieldErrors{}
	}
	fields := make([]render.HTML, len(doc.Fields))
	for i := range doc.Fields {
		fields[i] = renderField(&doc.Fields[i], values, errs)
	}
	return ui.Form(ui.FormConfig{
		ID: "fb-live-form", Action: action, Method: "POST",
		Errors: errs, SubmitLabel: "Submit", ExtraAttrs: html.Attrs{"novalidate": ""},
	}, fields...)
}

func renderField(f *Field, values url.Values, errs ui.FieldErrors) render.HTML {
	id, value, errMsg := liveInputID(f.Name), values.Get(f.Name), errs[f.Name]
	switch f.Type {
	case "select":
		opts := make([]ui.SelectOption, 0, len(f.Options)+1)
		opts = append(opts, ui.SelectOption{Value: "", Text: "Choose…"})
		for _, o := range f.Options {
			opts = append(opts, ui.SelectOption{Value: o, Text: o, Selected: value == o})
		}
		return ui.Select(ui.SelectConfig{Name: f.Name, Label: f.Label, ID: id, Options: opts, Help: f.Help, Error: errMsg})
	case "checkbox":
		return ui.Checkbox(ui.ToggleConfig{Name: f.Name, Label: f.Label, Help: f.Help, Error: errMsg, Checked: values.Has(f.Name)})
	case "textarea":
		return ui.TextArea(ui.TextAreaConfig{Name: f.Name, ID: id, Label: f.Label, Value: value, Rows: 4, Placeholder: f.Label, Help: f.Help, Error: errMsg})
	default:
		return ui.FormField(ui.FormFieldConfig{
			Label: f.Label, For: id, Help: f.Help, Error: errMsg, Required: f.Required,
			Input: func(c headless.FieldControl) render.HTML {
				c.Required = false
				return ui.Control(ui.ControlConfig{Field: c, Type: f.Type, Name: f.Name, Value: value, Placeholder: f.Label})
			},
		})
	}
}

// ValidateValues applies every schema rule server-side to submitted form values.
func ValidateValues(doc Doc, vals url.Values) ui.FieldErrors {
	errs := ui.FieldErrors{}
	for i := range doc.Fields {
		if msg := validateFieldValue(&doc.Fields[i], vals); msg != "" {
			errs[doc.Fields[i].Name] = msg
		}
	}
	return errs
}

func validateFieldValue(f *Field, vals url.Values) string {
	if f.Type == "checkbox" {
		if f.Required && !vals.Has(f.Name) {
			return "This box must be checked."
		}
		return ""
	}
	value := strings.TrimSpace(vals.Get(f.Name))
	if value == "" {
		if f.Required {
			return "This field is required."
		}
		return ""
	}
	switch f.Type {
	case "email":
		if addr, err := mail.ParseAddress(value); err != nil || addr.Address != value {
			return "Enter a valid email address."
		}
	case "number":
		n, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return "Enter a number."
		}
		if f.Rules.Min != nil && n < *f.Rules.Min {
			return fmt.Sprintf("Must be at least %v.", *f.Rules.Min)
		}
		if f.Rules.Max != nil && n > *f.Rules.Max {
			return fmt.Sprintf("Must be at most %v.", *f.Rules.Max)
		}
	case "date":
		if _, err := time.Parse("2006-01-02", value); err != nil {
			return "Enter a date as YYYY-MM-DD."
		}
	case "select":
		if !slices.Contains(f.Options, value) {
			return "Choose one of the listed options."
		}
	}
	if hasLengthRules(f.Type) {
		n := utf8.RuneCountInString(value)
		if f.Rules.MinLength != nil && n < int(*f.Rules.MinLength) {
			return fmt.Sprintf("Use at least %d characters.", int(*f.Rules.MinLength))
		}
		if f.Rules.MaxLength != nil && n > int(*f.Rules.MaxLength) {
			return fmt.Sprintf("Use at most %d characters.", int(*f.Rules.MaxLength))
		}
	}
	if hasPattern(f.Type) && f.Rules.Pattern != "" {
		re, err := regexp.Compile(f.Rules.Pattern)
		if err != nil {
			return "This field's rule is broken on the server; it was refused."
		}
		if !re.MatchString(value) {
			return "This value does not match the required pattern (" + f.Rules.Pattern + ")."
		}
	}
	return ""
}
