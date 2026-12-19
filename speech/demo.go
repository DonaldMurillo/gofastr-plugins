package speech

import (
	"github.com/DonaldMurillo/gofastr/core-ui/component"
	"github.com/DonaldMurillo/gofastr/core-ui/html"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework/ui"
	"github.com/DonaldMurillo/gofastr/framework/ui/icons"
)

type demoScreen struct {
	body func() render.HTML
}

func (s demoScreen) Render() render.HTML { return s.body() }

var _ component.Component = demoScreen{}

// DemoView returns the dictation demo UI using standard framework/ui fields
// and buttons (zero bespoke CSS). Apps using uihost can mount it directly as a
// screen body.
func (p *Plugin) DemoView() render.HTML {
	return ui.Stack(ui.StackConfig{},
		ui.TextField(ui.TextFieldConfig{
			ID:      "speech-subject",
			Name:    "subject",
			Label:   "Subject (auto mic button)",
			Dictate: true,
		}),
		ui.TextArea(ui.TextAreaConfig{
			ID:      "speech-notes",
			Name:    "notes",
			Label:   "Notes (auto mic button)",
			Rows:    4,
			Dictate: true,
		}),
		ui.Cluster(ui.ClusterConfig{},
			ui.TextField(ui.TextFieldConfig{
				ID:      "speech-custom",
				Name:    "custom",
				Label:   "Custom trigger field",
				Dictate: true,
			}),
			ui.Button(ui.ButtonConfig{
				ID:       "speech-custom-trigger",
				Label:    "Dictate",
				Icon:     icons.Mic,
				IconOnly: true,
				Variant:  ui.ButtonGhost,
				ExtraAttrs: html.Attrs{
					"data-cui-dictate-trigger": "speech-custom",
				},
			}),
		),
	)
}

func (p *Plugin) renderDemo() render.HTML {
	return html.Main(html.MainConfig{}, p.DemoView())
}
