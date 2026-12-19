// Package speech is a GoFastr plugin that wires on-device Whisper
// speech-to-text dictation on top of GoFastr's core-ui/compute worker and
// framework/ui's built-in dictate behaviour.
//
// The core framework owns audio capture, resampling to 16 kHz mono PCM,
// cursor insertion, accessibility announcements, and the kit mic button
// template (zero bespoke CSS). This plugin supplies only the Whisper ES module
// worker, registers the app-provided ONNX/Transformers.js runtime and model
// filesystems under core-ui/compute, and publishes the #gofastr-dictate data
// block so any ui.TextField or ui.TextArea with Dictate: true works out of
// the box.
package speech

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/DonaldMurillo/gofastr/core-ui/compute"
	"github.com/DonaldMurillo/gofastr/core-ui/registry"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/pluginhost"
)

// Identity, compute, and route constants.
const (
	Name        = "speech"
	Version     = "0.1.0"
	RoutePrefix = "/__gofastr/plugin/speech"

	// Compute worker and filesystem registration names.
	WorkerName    = "speech-whisper"
	RuntimeFSName = "speech-runtime"
	ModelsFSName  = "speech-models"

	// DefaultModel is the default Whisper model directory expected under the
	// models fs.FS (e.g. whisper-tiny.en/config.json, onnx/...).
	DefaultModel = "whisper-tiny.en"

	// DemoURL is the self-contained demo route mounted when WithDemoPage is set.
	DemoURL = "/speech"
)

// DefaultCapabilities is the grant set advertised by this plugin.
func DefaultCapabilities() []string {
	return []string{"speech:transcribe"}
}

// dictateDataBlock is the JSON payload published to #gofastr-dictate for
// framework/ui's dictate behaviour.
type dictateDataBlock struct {
	Worker string            `json:"worker"`
	Model  string            `json:"model"`
	Config dictateWorkerConf `json:"config"`
}

type dictateWorkerConf struct {
	RuntimeBase string `json:"runtimeBase"`
	ModelsBase  string `json:"modelsBase"`
	Language    string `json:"language,omitempty"`
}

// swapFS delegates fs.FS calls to an atomically replaceable backing fs.FS so
// repeated Init calls (e.g. across tests in one process) can update the active
// runtime or model tree while keeping compute.RegisterFS idempotent on the
// same comparable *swapFS pointer.
type swapFS struct {
	mu   sync.RWMutex
	base fs.FS
}

func (s *swapFS) set(f fs.FS) {
	s.mu.Lock()
	s.base = f
	s.mu.Unlock()
}

func (s *swapFS) Open(name string) (fs.File, error) {
	s.mu.RLock()
	f := s.base
	s.mu.RUnlock()
	if f == nil {
		return nil, fs.ErrNotExist
	}
	return f.Open(name)
}

var (
	registerOnce    sync.Once
	activeDataBlock atomic.Pointer[[]byte]
	activeRuntimeFS = &swapFS{}
	activeModelsFS  = &swapFS{}
)

// Plugin is the on-device Whisper speech-to-text plugin. It implements
// [framework.Plugin].
type Plugin struct {
	capabilities []string
	models       fs.FS
	runtime      fs.FS
	model        string
	language     string
	workerName   string
	workerJS     []byte
	withDemoPage bool
}

// Option configures a [Plugin].
type Option func(*Plugin)

// WithModels supplies the read-only filesystem containing Whisper model
// directories (such as os.DirFS("./speech-models") or an embed.FS). Each model
// lives under <model>/ (for example whisper-tiny.en/config.json and
// whisper-tiny.en/onnx/encoder_model_quantized.onnx).
func WithModels(fsys fs.FS) Option {
	return func(p *Plugin) { p.models = fsys }
}

// WithRuntime supplies the read-only filesystem containing the pinned
// Transformers.js + ONNX Runtime Web assets (transformers.web.min.js,
// ort.webgpu.bundle.min.mjs, ort-wasm-simd-threaded.mjs, and
// ort-wasm-simd-threaded.wasm). See speech/scripts/fetch-runtime.sh.
func WithRuntime(fsys fs.FS) Option {
	return func(p *Plugin) { p.runtime = fsys }
}

// WithModel sets the default Whisper model directory name published in
// #gofastr-dictate (defaults to [DefaultModel]). Individual inputs may still
// override it via data-cui-dictate="<model>".
func WithModel(model string) Option {
	return func(p *Plugin) {
		if model != "" {
			p.model = model
		}
	}
}

// WithLanguage sets an optional default language code (for example "en" or
// "es") forwarded to multilingual Whisper models when an input does not set
// data-cui-dictate-lang.
func WithLanguage(lang string) Option {
	return func(p *Plugin) { p.language = lang }
}

// WithCapabilities overrides the grant set advertised by [DefaultCapabilities].
func WithCapabilities(caps ...string) Option {
	return func(p *Plugin) { p.capabilities = append([]string{}, caps...) }
}

// WithDemoPage registers a self-contained dictation demo page at [DemoURL]
// using GoFastr's standard UI fields (zero bespoke CSS).
func WithDemoPage() Option {
	return func(p *Plugin) { p.withDemoPage = true }
}

// withWorkerOverride lets tests substitute a lightweight compute worker under
// a distinct worker name without modifying the default Whisper worker bytes.
func withWorkerOverride(name string, src []byte) Option {
	return func(p *Plugin) {
		if name != "" && len(src) > 0 {
			p.workerName = name
			p.workerJS = append([]byte(nil), src...)
		}
	}
}

// New constructs a [Plugin] with the given options.
func New(opts ...Option) *Plugin {
	p := &Plugin{
		capabilities: DefaultCapabilities(),
		model:        DefaultModel,
		workerName:   WorkerName,
		workerJS:     whisperWorkerJS,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	if len(p.capabilities) == 0 {
		p.capabilities = DefaultCapabilities()
	}
	return p
}

// Name implements [framework.Plugin].
func (p *Plugin) Name() string { return Name }

// Capabilities returns the grant set this plugin advertises.
func (p *Plugin) Capabilities() []string {
	return append([]string{}, p.capabilities...)
}

// Manifest describes this plugin's capabilities and host requirements
// (including permissions-policy:microphone).
func (p *Plugin) Manifest() pluginhost.Manifest {
	return pluginhost.Manifest{
		Title:            "Speech-to-text dictation",
		Capabilities:     p.Capabilities(),
		HostRequirements: []string{"permissions-policy:microphone"},
	}
}

// DataBlockJSON returns the serialized #gofastr-dictate payload that this
// plugin publishes for framework/ui's dictate behaviour.
func (p *Plugin) DataBlockJSON() ([]byte, error) {
	blk := dictateDataBlock{
		Worker: p.workerName,
		Model:  p.model,
		Config: dictateWorkerConf{
			RuntimeBase: "/__gofastr/compute/" + RuntimeFSName + "/",
			ModelsBase:  "/__gofastr/compute/" + ModelsFSName + "/",
			Language:    p.language,
		},
	}
	return json.Marshal(blk)
}

// Init implements [framework.Plugin]. It registers the Whisper ES module
// worker and asset filesystems with core-ui/compute, publishes the
// #gofastr-dictate data block, and optionally mounts the demo page.
func (p *Plugin) Init(app *framework.App) error {
	if p.models == nil {
		return errors.New("speech: WithModels(fs.FS) is required")
	}
	if p.runtime == nil && p.workerName == WorkerName {
		return errors.New("speech: WithRuntime(fs.FS) is required for the Whisper worker")
	}

	raw, err := p.DataBlockJSON()
	if err != nil {
		return fmt.Errorf("speech: marshal dictate config: %w", err)
	}

	compute.RegisterWorkerWithOptions(p.workerName, p.workerJS, compute.WorkerOptions{
		Module:  true,
		Timeout: compute.NoTimeout,
	})
	activeRuntimeFS.set(p.runtime)
	activeModelsFS.set(p.models)
	activeDataBlock.Store(&raw)

	registerOnce.Do(func() {
		compute.RegisterFS(RuntimeFSName, activeRuntimeFS)
		compute.RegisterFS(ModelsFSName, activeModelsFS)
		registry.RegisterDataBlock("gofastr-dictate", func() []byte {
			ptr := activeDataBlock.Load()
			if ptr == nil {
				return nil
			}
			return *ptr
		})
	})

	if p.withDemoPage && app != nil && app.Router() != nil {
		app.Router().Get(DemoURL, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Permissions-Policy", "geolocation=(), microphone=(self), camera=()")
			render.RespondHTML(w, p.renderDemo())
		}))
	}
	return nil
}
