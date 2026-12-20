package main

import (
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"testing/fstest"

	"github.com/DonaldMurillo/gofastr-plugins/speech"
	coreapp "github.com/DonaldMurillo/gofastr/core-ui/app"
	"github.com/DonaldMurillo/gofastr/core-ui/component"
	"github.com/DonaldMurillo/gofastr/core-ui/compute"
	"github.com/DonaldMurillo/gofastr/core-ui/html"
	"github.com/DonaldMurillo/gofastr/core-ui/registry"
	"github.com/DonaldMurillo/gofastr/core-ui/style"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/core/router"
	"github.com/DonaldMurillo/gofastr/framework/ui"
	"github.com/DonaldMurillo/gofastr/framework/ui/icons"
	"github.com/DonaldMurillo/gofastr/framework/ui/theme"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
)

//go:embed localai_onnx_worker.js
var localAIOnnxWorkerJS []byte

//go:embed localai_cactus_worker.js
var localAICactusWorkerJS []byte

//go:embed localai_client.js
var localAIClientJS string

//go:embed samples/*.jpg
var localAISamplesFS embed.FS

var (
	_ = registry.RegisterBehavior(
		"example-local-ai",
		localAIClientJS,
		registry.Markers("[data-example-local-ai]"),
		registry.Requires("compute"),
	)
	localAIStyle = registry.RegisterStyle("example-local-ai", func(_ style.Theme) string {
		return `[data-example-local-ai] canvas {
  display: block;
  inline-size: 100%;
  min-inline-size: 0;
  max-inline-size: 100%;
  block-size: auto;
  border-radius: var(--radii-md, 8px);
  border: var(--stroke-thin, 1px) solid var(--color-border);
  background: var(--color-surface-soft);
}
[data-example-local-ai] .localai-credit {
  margin: 0;
  font-size: var(--text-xs, 0.75rem);
  color: var(--color-text-muted);
}
[data-example-local-ai] .localai-credit a {
  color: inherit;
  text-decoration: underline;
}`
	})
	localAIConfigOnce sync.Once
	localAIConfigJSON atomic.Pointer[[]byte]
)

type localAISample struct {
	ID         string `json:"id"`
	URL        string `json:"url"`
	Title      string `json:"title"`
	Creator    string `json:"creator"`
	License    string `json:"license"`
	LicenseURL string `json:"licenseUrl"`
	SourceURL  string `json:"sourceUrl"`
}

type localAIConfig struct {
	OnnxWorker   string            `json:"onnxWorker"`
	OnnxModel    string            `json:"onnxModel"`
	OnnxConfig   map[string]string `json:"onnxConfig"`
	CactusWorker string            `json:"cactusWorker"`
	CactusModel  string            `json:"cactusModel"`
	NeedleModel  string            `json:"needleModel"`
	CactusConfig map[string]string `json:"cactusConfig"`
	Samples      []localAISample   `json:"samples"`
}

type localAIScreen struct{}

func (localAIScreen) Render() render.HTML {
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
				Eyebrow:  "core-ui/compute · local wasm",
				Title:    "On-device vision, speech & tools",
				Subtitle: "Five browser models running in same-origin Web Workers over core-ui/compute: ONNX MobileNetV4, Whisper, and Cactus Mirage, Whistle & Needle 3.",
				Footer: ui.Cluster(ui.ClusterConfig{Gap: ui.GapSM},
					ui.StatusBadge(ui.StatusBadgeConfig{Label: "ONNX · MobileNetV4", Variant: ui.StatusInfo}),
					ui.StatusBadge(ui.StatusBadgeConfig{Label: "Cactus · Mirage", Variant: ui.StatusInfo}),
					ui.StatusBadge(ui.StatusBadgeConfig{Label: "Cactus · Whistle", Variant: ui.StatusInfo}),
					ui.StatusBadge(ui.StatusBadgeConfig{Label: "Cactus · Needle 3", Variant: ui.StatusInfo}),
					ui.StatusBadge(ui.StatusBadgeConfig{Label: "Whisper · tiny.en", Variant: ui.StatusInfo}),
					ui.StatusBadge(ui.StatusBadgeConfig{Label: "connect-src 'self'", Variant: ui.StatusNeutral}),
				),
			}),

			localAIStyle.WrapHTML(
				html.Div(html.DivConfig{
					ExtraAttrs: html.Attrs{
						"data-example-local-ai": "",
						"data-cui-compute":      "",
					},
				},
					ui.Stack(ui.StackConfig{Gap: ui.GapLG},
						ui.Card(ui.CardConfig{
							Heading:     "Image recognition",
							Description: "Pick an image or use a sample, then run both models on the same pixels. Cactus Mirage boxes are drawn onto the preview.",
						},
							ui.Stack(ui.StackConfig{Gap: ui.GapMD},
								ui.Grid(ui.GridConfig{Min: "18rem", Gap: ui.GapLG},
									ui.Stack(ui.StackConfig{Gap: ui.GapSM},
										render.HTML(`<canvas id="vision-canvas" width="600" height="450" aria-label="Selected image preview"></canvas>`),
										render.HTML(`<p id="vision-attribution" class="localai-credit"></p>`),
									),
									ui.Stack(ui.StackConfig{Gap: ui.GapMD},
										ui.FileDropzone(ui.FileDropzoneConfig{
											ID:     "vision-upload",
											Name:   "image",
											Label:  "Image",
											Prompt: "Drop an image or click to browse",
											Accept: "image/*",
										}),
										ui.Cluster(ui.ClusterConfig{Gap: ui.GapSM, Align: ui.AlignCenter},
											ui.Button(ui.ButtonConfig{
												ID:      "vision-run-both",
												Label:   "Analyze image",
												Icon:    icons.Play,
												Variant: ui.ButtonPrimary,
											}),
											ui.Button(ui.ButtonConfig{
												ID:      "vision-sample-dog",
												Label:   "Pool dog",
												Icon:    icons.Image,
												Variant: ui.ButtonSecondary,
												Size:    ui.ButtonSizeSmall,
											}),
											ui.Button(ui.ButtonConfig{
												ID:      "vision-sample-street",
												Label:   "Billboard OCR",
												Icon:    icons.Image,
												Variant: ui.ButtonSecondary,
												Size:    ui.ButtonSizeSmall,
											}),
											ui.Button(ui.ButtonConfig{
												ID:      "vision-sample-cafe",
												Label:   "Latte",
												Icon:    icons.Image,
												Variant: ui.ButtonSecondary,
												Size:    ui.ButtonSizeSmall,
											}),
										),
									),
								),

								ui.Grid(ui.GridConfig{Min: "20rem", Gap: ui.GapLG},
									ui.Card(ui.CardConfig{
										Heading:     "ONNX · MobileNetV4",
										Description: "7.5 MB fp16 classifier via Transformers.js.",
									},
										ui.Stack(ui.StackConfig{Gap: ui.GapMD},
											ui.Cluster(ui.ClusterConfig{Justify: ui.JustifyBetween, Align: ui.AlignCenter},
												ui.StatusBadge(ui.StatusBadgeConfig{
													ID:      "onnx-state",
													Label:   "idle",
													Variant: ui.StatusNeutral,
													Dot:     true,
												}),
											),
											ui.Progress(ui.ProgressConfig{
												ID:          "onnx-meter",
												Label:       "Status",
												ShowLabel:   true,
												Value:       0,
												Max:         100,
												Description: "Ready",
											}),
											ui.CodeBlock(ui.CodeBlockConfig{
												ID:       "onnx-output",
												Filename: "top-5 labels",
												Code:     "Click Analyze image…",
												Scroll:   true,
												Wrap:     true,
											}),
										),
									),

									ui.Card(ui.CardConfig{
										Heading:     "Cactus · Mirage",
										Description: "21.6 MB vision-language model on cactus.wasm (scene, boxes, OCR).",
									},
										ui.Stack(ui.StackConfig{Gap: ui.GapMD},
											ui.Cluster(ui.ClusterConfig{Justify: ui.JustifyBetween, Align: ui.AlignCenter},
												ui.StatusBadge(ui.StatusBadgeConfig{
													ID:      "cactus-state",
													Label:   "idle",
													Variant: ui.StatusNeutral,
													Dot:     true,
												}),
											),
											ui.Progress(ui.ProgressConfig{
												ID:          "cactus-meter",
												Label:       "Status",
												ShowLabel:   true,
												Value:       0,
												Max:         100,
												Description: "Ready",
											}),
											ui.CodeBlock(ui.CodeBlockConfig{
												ID:       "cactus-output",
												Filename: "mirage json",
												Code:     "Click Analyze image…",
												Scroll:   true,
												Wrap:     true,
											}),
										),
									),
								),
							),
						),

						ui.Card(ui.CardConfig{
							Heading:     "Tool calling · Cactus Needle 3",
							Description: "35.3 MB tool-calling LLM running on the same cactus.wasm runtime. Speak a request via Cactus Whistle or pick a preset, then extract structured tool calls.",
						},
							ui.Grid(ui.GridConfig{Min: "20rem", Gap: ui.GapLG},
								ui.Stack(ui.StackConfig{Gap: ui.GapMD},
									ui.TextArea(ui.TextAreaConfig{
										ID:            "needle-prompt",
										Name:          "needle_prompt",
										Label:         "Command (or dictate via Cactus Whistle)",
										Value:         "Check the weather in Tokyo and set a 5 minute pasta timer.",
										Rows:          3,
										Autogrow:      true,
										Dictate:       true,
										DictateWorker: "vision-cactus",
										DictateModel:  "whistle.cact",
									}),
									ui.Cluster(ui.ClusterConfig{Gap: ui.GapSM, Align: ui.AlignCenter},
										ui.Button(ui.ButtonConfig{
											ID:      "needle-run",
											Label:   "Run tools",
											Icon:    icons.Play,
											Variant: ui.ButtonPrimary,
										}),
										ui.Button(ui.ButtonConfig{
											ID:      "needle-preset-weather",
											Label:   "Weather + timer",
											Variant: ui.ButtonSecondary,
											Size:    ui.ButtonSizeSmall,
										}),
										ui.Button(ui.ButtonConfig{
											ID:      "needle-preset-calendar",
											Label:   "Calendar + email",
											Variant: ui.ButtonSecondary,
											Size:    ui.ButtonSizeSmall,
										}),
										ui.Button(ui.ButtonConfig{
											ID:      "needle-preset-home",
											Label:   "Smart home",
											Variant: ui.ButtonSecondary,
											Size:    ui.ButtonSizeSmall,
										}),
									),
								),
								ui.Stack(ui.StackConfig{Gap: ui.GapMD},
									ui.Cluster(ui.ClusterConfig{Justify: ui.JustifyBetween, Align: ui.AlignCenter},
										ui.StatusBadge(ui.StatusBadgeConfig{
											ID:      "needle-state",
											Label:   "idle",
											Variant: ui.StatusNeutral,
											Dot:     true,
										}),
									),
									ui.Progress(ui.ProgressConfig{
										ID:          "needle-meter",
										Label:       "Status",
										ShowLabel:   true,
										Value:       0,
										Max:         100,
										Description: "Ready",
									}),
									ui.CodeBlock(ui.CodeBlockConfig{
										ID:       "needle-output",
										Filename: "needle3 tool calls",
										Code:     "Click Run tools…",
										Scroll:   true,
										Wrap:     true,
									}),
								),
							),
						),
					),
				),
			),

			ui.Grid(ui.GridConfig{Min: "20rem", Gap: ui.GapLG},
				ui.Card(ui.CardConfig{
					Heading:     "Built-in speech dictation (ONNX vs Cactus)",
					Description: "Both fields use Dictate: true with zero custom JS — the second swaps the engine via DictateWorker: \"vision-cactus\".",
				},
					ui.Stack(ui.StackConfig{Gap: ui.GapLG},
						ui.TextArea(ui.TextAreaConfig{
							ID:          "localai-notes",
							Name:        "notes",
							Label:       "Whisper (ONNX · whisper-tiny.en)",
							Placeholder: "Click the mic to dictate with Whisper…",
							Rows:        3,
							Autogrow:    true,
							Dictate:     true,
						}),
						ui.TextArea(ui.TextAreaConfig{
							ID:            "localai-whistle",
							Name:          "whistle_notes",
							Label:         "Cactus Whistle (16.9 MB WASM · 7 languages)",
							Placeholder:   "Click the mic to dictate with Cactus Whistle…",
							Rows:          3,
							Autogrow:      true,
							Dictate:       true,
							DictateWorker: "vision-cactus",
							DictateModel:  "whistle.cact",
						}),
					),
				),

				html.Div(html.DivConfig{
					ExtraAttrs: html.Attrs{"data-speech-custom-demo": ""},
				},
					ui.Card(ui.CardConfig{
						Heading:     "Custom speech UI via gofastr:dictate",
						Description: "DictateStatus: \"none\" suppresses the built-in pill so your own components drive the meter and transcript.",
					},
						ui.Stack(ui.StackConfig{Gap: ui.GapMD},
							ui.TextArea(ui.TextAreaConfig{
								ID:            "speech-custom",
								Name:          "custom",
								Label:         "Transcript log",
								Placeholder:   "Dictated lines appear here…",
								Rows:          3,
								Autogrow:      true,
								Dictate:       true,
								DictateStatus: "none",
							}),
							ui.Cluster(ui.ClusterConfig{
								Justify: ui.JustifyBetween,
								Align:   ui.AlignCenter,
								Gap:     ui.GapMD,
							},
								ui.Button(ui.ButtonConfig{
									ID:      "speech-custom-trigger",
									Label:   "Record",
									Icon:    icons.Mic,
									Variant: ui.ButtonPrimary,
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
		),
	)
}

var _ component.Component = localAIScreen{}

func demoVisionAssets() (onnxModels, cactusRuntime, cactusModels fs.FS) {
	if d := os.Getenv("GOFASTR_VISION_MODEL_DIR"); d != "" {
		onnxModels = os.DirFS(d)
	} else {
		onnxModels = demoOnnxVisionFS
	}
	if rt, md := os.Getenv("GOFASTR_CACTUS_RUNTIME_DIR"), os.Getenv("GOFASTR_CACTUS_MODEL_DIR"); rt != "" && md != "" {
		cactusRuntime = os.DirFS(rt)
		cactusModels = os.DirFS(md)
	} else {
		cactusRuntime = demoCactusRuntimeFS
		cactusModels = demoCactusModelsFS
	}
	return onnxModels, cactusRuntime, cactusModels
}

func registerLocalAIDemo(r *router.Router) {
	onnxModels, cactusRuntime, cactusModels := demoVisionAssets()

	compute.RegisterWorkerWithOptions("vision-onnx", localAIOnnxWorkerJS, compute.WorkerOptions{
		Module:  true,
		Timeout: compute.NoTimeout,
	})
	compute.RegisterWorkerWithOptions("vision-cactus", localAICactusWorkerJS, compute.WorkerOptions{
		Module:  false,
		Timeout: compute.NoTimeout,
	})
	compute.RegisterFS("vision-models", onnxModels)
	compute.RegisterFS("cactus-runtime", cactusRuntime)
	compute.RegisterFS("cactus-models", cactusModels)

	cfgBytes, _ := json.Marshal(localAIConfig{
		OnnxWorker: "vision-onnx",
		OnnxModel:  "mobilenetv4",
		OnnxConfig: map[string]string{
			"runtimeBase": "/__gofastr/compute/" + speech.RuntimeFSName + "/",
			"modelsBase":  "/__gofastr/compute/vision-models/",
		},
		CactusWorker: "vision-cactus",
		CactusModel:  "mirage.cact",
		NeedleModel:  "needle3.cact",
		CactusConfig: map[string]string{
			"runtimeBase": "/__gofastr/compute/cactus-runtime/",
			"modelsBase":  "/__gofastr/compute/cactus-models/",
		},
		Samples: []localAISample{
			{
				ID:         "dog",
				URL:        "/local-ai/samples/dog.jpg",
				Title:      "Happy Golden Retriever Dog in Pool on Floating Mattress",
				Creator:    "Beachfront Solutions",
				License:    "CC BY-SA 2.0",
				LicenseURL: "https://creativecommons.org/licenses/by-sa/2.0/",
				SourceURL:  "https://www.flickr.com/photos/63057306@N04/5734415538",
			},
			{
				ID:         "street",
				URL:        "/local-ai/samples/street.jpg",
				Title:      "City Light billboard, 1968",
				Creator:    "Seattle Municipal Archives",
				License:    "CC BY 2.0",
				LicenseURL: "https://creativecommons.org/licenses/by/2.0/",
				SourceURL:  "https://www.flickr.com/photos/24256351@N04/7678364242",
			},
			{
				ID:         "cafe",
				URL:        "/local-ai/samples/cafe.jpg",
				Title:      "Mojo Bicycle Cafe",
				Creator:    "lejoe",
				License:    "CC BY 2.0",
				LicenseURL: "https://creativecommons.org/licenses/by/2.0/",
				SourceURL:  "https://www.flickr.com/photos/21458229@N00/7700688776",
			},
		},
	})
	localAIConfigJSON.Store(&cfgBytes)
	localAIConfigOnce.Do(func() {
		registry.RegisterDataBlock("gofastr-local-ai", func() []byte {
			ptr := localAIConfigJSON.Load()
			if ptr == nil {
				return nil
			}
			return *ptr
		})
	})

	demoApp := coreapp.NewApp("Local AI Demo").WithTheme(theme.Default(theme.Overrides{}))
	demoApp.RegisterScreen(coreapp.NewScreen("/local-ai", localAIScreen{}).WithTitle("On-device vision & speech"), nil)
	demoHost := uihost.New(demoApp)
	r.Get("/local-ai/samples/{name}", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		name := req.PathValue("name")
		switch name {
		case "dog.jpg", "street.jpg", "cafe.jpg":
		default:
			http.NotFound(w, req)
			return
		}
		b, err := localAISamplesFS.ReadFile("samples/" + name)
		if err != nil {
			http.NotFound(w, req)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "public, max-age=3600")
		_, _ = w.Write(b)
	}))
	r.Get("/local-ai", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		doc, err := demoHost.RenderStaticPage(req.Context(), "/local-ai")
		if err != nil {
			http.Error(w, "local-ai demo render failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data: blob:; worker-src 'self'; connect-src 'self'; frame-ancestors 'self'; base-uri 'self'")
		render.RespondHTML(w, render.HTML(doc))
	}))
}

var (
	demoOnnxVisionFS    = fstest.MapFS{}
	demoCactusRuntimeFS = fstest.MapFS{}
	demoCactusModelsFS  = fstest.MapFS{}
)
