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

// DemoView returns the dictation demo UI built with framework/ui components.
// Apps using uihost can mount it directly as a screen body.
func (p *Plugin) DemoView() render.HTML {
	ready := p.assetsReady()
	var setupNotice render.HTML
	if !ready {
		setupNotice = ui.Callout(ui.CalloutConfig{
			Variant: ui.StatusInfo,
			Title:   "Whisper runtime and model weights not installed",
		}, html.Paragraph(html.TextConfig{},
			render.Text("Run speech/scripts/fetch-runtime.sh and speech/scripts/fetch-model.sh, then restart with GOFASTR_SPEECH_RUNTIME_DIR and GOFASTR_SPEECH_MODEL_DIR set. Dictation controls stay disabled until real assets are mounted."),
		))
	}
	return ui.Container(ui.ContainerConfig{
		Width: ui.ContainerPage,
		Pad:   ui.ContainerPadPage,
	},
		ui.Stack(ui.StackConfig{Gap: ui.GapXL},
			ui.Cluster(ui.ClusterConfig{
				Justify: ui.JustifyBetween,
				Align:   ui.AlignCenter,
				Gap:     ui.GapMD,
			},
				html.Link(html.LinkConfig{
					Href: "/",
					Text: "← Gallery",
				}),
				ui.ThemeToggle(ui.ThemeToggleConfig{
					Variant: ui.ThemeTogglePill,
				}),
			),

			ui.Hero(ui.HeroConfig{
				Eyebrow:  "speech · " + p.model,
				Title:    "Local speech to text",
				Subtitle: "Runs Whisper in a same-origin Web Worker over core-ui/compute. Audio stays in the browser.",
				Footer: ui.Cluster(ui.ClusterConfig{Gap: ui.GapSM},
					ui.StatusBadge(ui.StatusBadgeConfig{Label: p.model, Variant: ui.StatusInfo}),
					ui.StatusBadge(ui.StatusBadgeConfig{Label: "connect-src 'self'", Variant: ui.StatusNeutral}),
				),
			}),

			setupNotice,

			ui.Card(ui.CardConfig{
				Heading:     "Built-in dictation",
				Description: "Set Dictate: true on a field. The kit renders the trigger and status pill; DictateStatus can move the pill into any container.",
			},
				ui.Stack(ui.StackConfig{Gap: ui.GapLG},
					ui.TextArea(ui.TextAreaConfig{
						ID:          "speech-notes",
						Name:        "notes",
						Label:       "Notes",
						Placeholder: "Click the mic to dictate…",
						Rows:        4,
						Autogrow:    true,
						Dictate:     true,
						Disabled:    !ready,
					}),
					ui.Stack(ui.StackConfig{Gap: ui.GapSM},
						ui.TextField(ui.TextFieldConfig{
							ID:            "speech-subject",
							Name:          "subject",
							Label:         "Subject (slotted status)",
							Placeholder:   "Status pill renders in the slot below…",
							Dictate:       true,
							DictateStatus: "speech-subject-slot",
							Disabled:      !ready,
						}),
						html.Div(html.DivConfig{ID: "speech-subject-slot"}),
					),
				),
			),

			html.Div(html.DivConfig{
				ExtraAttrs: html.Attrs{"data-speech-custom-demo": ""},
			},
				ui.Card(ui.CardConfig{
					Heading:     "Custom UI via gofastr:dictate",
					Description: "DictateStatus: \"none\" turns off the default pill so your own components drive the trigger, meter, and transcript insertion.",
				},
					ui.Stack(ui.StackConfig{Gap: ui.GapMD},
						ui.TextArea(ui.TextAreaConfig{
							ID:            "speech-custom",
							Name:          "custom",
							Label:         "Transcript log",
							Placeholder:   "Dictated lines appear here…",
							Rows:          4,
							Autogrow:      true,
							Dictate:       true,
							DictateStatus: "none",
							Disabled:      !ready,
						}),
						ui.Cluster(ui.ClusterConfig{
							Justify: ui.JustifyBetween,
							Align:   ui.AlignCenter,
							Gap:     ui.GapMD,
						},
							ui.Button(ui.ButtonConfig{
								ID:       "speech-custom-trigger",
								Label:    "Record",
								Icon:     icons.Mic,
								Variant:  ui.ButtonPrimary,
								Disabled: !ready,
								ExtraAttrs: html.Attrs{
									"data-cui-dictate-trigger": "speech-custom",
								},
							}),
							ui.StatusBadge(ui.StatusBadgeConfig{
								ID:      "speech-custom-state",
								Label:   "idle",
								Variant: ui.StatusNeutral,
								Dot:     true,
							}),
						),
						ui.Progress(ui.ProgressConfig{
							ID:          "speech-custom-meter",
							Label:       "Mic / download level",
							ShowLabel:   true,
							Value:       0,
							Max:         100,
							Description: "Idle",
						}),
						ui.Switch(ui.ToggleConfig{
							ID:      "speech-custom-timestamp",
							Name:    "timestamp",
							Label:   "Prefix transcripts with [HH:MM:SS] via preventDefault()",
							Checked: true,
						}),
						ui.CodeBlock(ui.CodeBlockConfig{
							ID:       "speech-custom-log",
							Filename: "gofastr:dictate",
							Code:     "Waiting for events…",
							Scroll:   true,
							Wrap:     true,
						}),
					),
				),
			),
		),
	)
}

func (p *Plugin) renderDemo() render.HTML {
	return p.DemoView()
}
