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
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	coreapp "github.com/DonaldMurillo/gofastr/core-ui/app"
	"github.com/DonaldMurillo/gofastr/core-ui/component"
	"github.com/DonaldMurillo/gofastr/core-ui/compute"
	"github.com/DonaldMurillo/gofastr/core-ui/registry"
	"github.com/DonaldMurillo/gofastr/core/middleware"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/core/router"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/pluginhost"
	"github.com/DonaldMurillo/gofastr/framework/ui/theme"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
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

	// DefaultTimeout is the default per-task compute deadline for the Whisper
	// worker. Generous enough for first-time model fetch + transcription while
	// preventing a stalled worker from locking the UI indefinitely.
	DefaultTimeout = 5 * time.Minute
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

var (
	initMu          sync.Mutex
	registeredFS    = map[string]fs.FS{}
	registeredBlock []byte
	demoMounted     = map[*router.Router]bool{}
	dataBlockOnce   sync.Once
	activeDataBlock atomic.Pointer[[]byte]
)

// Plugin is the on-device Whisper speech-to-text plugin. It implements
// [framework.Plugin].
type Plugin struct {
	capabilities  []string
	models        fs.FS
	runtime       fs.FS
	model         string
	language      string
	timeout       time.Duration
	workerName    string
	workerJS      []byte
	runtimeFSName string
	modelsFSName  string
	withDemoPage  bool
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

// WithTimeout overrides the per-task compute worker deadline (defaults to
// [DefaultTimeout]). Pass [compute.NoTimeout] only if you explicitly want no
// deadline.
func WithTimeout(d time.Duration) Option {
	return func(p *Plugin) {
		if d > 0 || d == compute.NoTimeout {
			p.timeout = d
		}
	}
}

// WithFSNames overrides the core-ui/compute filesystem registration names
// (defaulting to [RuntimeFSName] and [ModelsFSName]). Useful when a process or
// test suite mounts multiple independent speech plugin instances.
func WithFSNames(runtimeName, modelsName string) Option {
	return func(p *Plugin) {
		if runtimeName != "" {
			p.runtimeFSName = runtimeName
		}
		if modelsName != "" {
			p.modelsFSName = modelsName
		}
	}
}

// WithDemoPage registers a dictation demo page at [DemoURL] using GoFastr's
// standard UI fields (zero bespoke CSS). The page renders without minting or
// overwriting the host app's session cookie, and expects the app's uihost to
// serve /__gofastr/* runtime and compute assets.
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
		capabilities:  DefaultCapabilities(),
		model:         DefaultModel,
		timeout:       DefaultTimeout,
		workerName:    WorkerName,
		workerJS:      whisperWorkerJS,
		runtimeFSName: RuntimeFSName,
		modelsFSName:  ModelsFSName,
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

// DemoScreen returns the demo UI as a [component.Component] so apps with their
// own [uihost.UIHost] can register it directly as a screen.
func (p *Plugin) DemoScreen() component.Component {
	return demoScreen{body: p.renderDemo}
}

// Manifest describes this plugin's worker entry, CSP, capabilities, and host
// requirements (including permissions-policy:microphone). Note that 'wasm-unsafe-eval'
// applies to the core-ui/compute worker CSP (not a framed pluginhost document,
// which is why plugins.json omits a framed "csp" array for speech).
func (p *Plugin) Manifest() pluginhost.Manifest {
	return pluginhost.Manifest{
		Entry:            "/__gofastr/compute/" + p.workerName + ".js",
		Title:            "Speech-to-text dictation",
		Schema:           "speech-v1",
		CSP:              []string{"'wasm-unsafe-eval'"},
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
			RuntimeBase: "/__gofastr/compute/" + p.runtimeFSName + "/",
			ModelsBase:  "/__gofastr/compute/" + p.modelsFSName + "/",
			Language:    p.language,
		},
	}
	return json.Marshal(blk)
}

func isNilFS(fsys fs.FS) bool {
	if fsys == nil {
		return true
	}
	switch v := reflect.ValueOf(fsys); v.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice, reflect.UnsafePointer:
		return v.IsNil()
	}
	return false
}

func sameFS(a, b fs.FS) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	va, vb := reflect.ValueOf(a), reflect.ValueOf(b)
	if va.Type() != vb.Type() {
		return false
	}
	if va.Type().Comparable() {
		return a == b
	}
	switch va.Kind() {
	case reflect.Map, reflect.Slice, reflect.Pointer, reflect.Func, reflect.UnsafePointer:
		return va.Pointer() == vb.Pointer()
	}
	return false
}

// assetsReady reports whether the configured runtime and model filesystems
// contain the minimum files needed for client-side transcription.
func (p *Plugin) assetsReady() bool {
	if isNilFS(p.models) {
		return false
	}
	if _, err := fs.Stat(p.models, p.model+"/config.json"); err != nil {
		return false
	}
	if p.workerName == WorkerName {
		if isNilFS(p.runtime) {
			return false
		}
		for _, name := range []string{
			"transformers.web.min.js",
			"ort.webgpu.bundle.min.mjs",
			"ort-wasm-simd-threaded.mjs",
			"ort-wasm-simd-threaded.wasm",
		} {
			if _, err := fs.Stat(p.runtime, name); err != nil {
				return false
			}
		}
		for _, name := range []string{
			p.model + "/onnx/encoder_model_quantized.onnx",
			p.model + "/onnx/decoder_model_merged_quantized.onnx",
		} {
			if _, err := fs.Stat(p.models, name); err != nil {
				return false
			}
		}
	}
	return true
}

func expectedWorkerTimeout(d time.Duration) (ms int64, has bool) {
	if d == compute.NoTimeout {
		return 0, true
	}
	if d > 0 {
		ms = d.Milliseconds()
		if ms == 0 {
			ms = 1
		}
		return ms, true
	}
	return 0, false
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func validModelName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// Init implements [framework.Plugin]. It registers the Whisper ES module
// worker and raw asset filesystems directly with core-ui/compute (preserving
// os.Root kernel confinement for os.DirFS trees), publishes the
// #gofastr-dictate data block, and optionally mounts the demo page.
func (p *Plugin) Init(app *framework.App) error {
	if isNilFS(p.models) {
		return errors.New("speech: WithModels(fs.FS) is required")
	}
	if isNilFS(p.runtime) && p.workerName == WorkerName {
		return errors.New("speech: WithRuntime(fs.FS) is required for the Whisper worker")
	}
	if !validModelName(p.model) {
		return fmt.Errorf("speech: invalid model name %q", p.model)
	}
	if !compute.ValidName(p.runtimeFSName) || !compute.ValidName(p.modelsFSName) {
		return fmt.Errorf("speech: invalid compute FS names (%q, %q)", p.runtimeFSName, p.modelsFSName)
	}

	raw, err := p.DataBlockJSON()
	if err != nil {
		return fmt.Errorf("speech: marshal dictate config: %w", err)
	}

	var mountDemo bool
	if err := func() error {
		initMu.Lock()
		defer initMu.Unlock()

		if len(registeredBlock) > 0 && !bytes.Equal(registeredBlock, raw) {
			return fmt.Errorf("speech: already initialized with a different dictation config; only one speech configuration is supported per process")
		}
		if prevWorker, exists := compute.LookupWorker(p.workerName); exists {
			wantMS, wantHas := expectedWorkerTimeout(p.timeout)
			gotMS, gotHas := prevWorker.TimeoutMS()
			if !prevWorker.Module() || prevWorker.Hash() != sha256Hex(p.workerJS) || gotHas != wantHas || gotMS != wantMS {
				return fmt.Errorf("speech: compute worker %q already registered with conflicting script or options", p.workerName)
			}
		}
		checkFS := func(name string, fsys fs.FS) error {
			if prev, exists := registeredFS[name]; exists {
				if !sameFS(prev, fsys) {
					return fmt.Errorf("speech: compute FS %q already registered with a different filesystem", name)
				}
				return nil
			}
			if _, exists := compute.LookupFS(name); exists {
				return fmt.Errorf("speech: compute FS %q already registered externally", name)
			}
			return nil
		}
		if !isNilFS(p.runtime) {
			if err := checkFS(p.runtimeFSName, p.runtime); err != nil {
				return err
			}
		}
		if err := checkFS(p.modelsFSName, p.models); err != nil {
			return err
		}
		if !isNilFS(p.runtime) && p.runtimeFSName == p.modelsFSName && !sameFS(p.runtime, p.models) {
			return fmt.Errorf("speech: runtime and models FS share name %q with different filesystems", p.runtimeFSName)
		}

		compute.RegisterWorkerWithOptions(p.workerName, p.workerJS, compute.WorkerOptions{
			Module:  true,
			Timeout: p.timeout,
		})
		if !isNilFS(p.runtime) {
			compute.RegisterFS(p.runtimeFSName, p.runtime)
			registeredFS[p.runtimeFSName] = p.runtime
		}
		compute.RegisterFS(p.modelsFSName, p.models)
		registeredFS[p.modelsFSName] = p.models

		if !bytes.Equal(registeredBlock, raw) {
			blockCopy := append([]byte(nil), raw...)
			registeredBlock = blockCopy
			activeDataBlock.Store(&blockCopy)
		}
		dataBlockOnce.Do(func() {
			registry.RegisterDataBlock("gofastr-dictate", func() []byte {
				ptr := activeDataBlock.Load()
				if ptr == nil {
					return nil
				}
				return *ptr
			})
		})

		if p.withDemoPage && app != nil && app.Router() != nil && !demoMounted[app.Router()] {
			demoMounted[app.Router()] = true
			mountDemo = true
		}
		return nil
	}(); err != nil {
		return err
	}

	if mountDemo {
		demoApp := coreapp.NewApp("Speech Dictation Demo").WithTheme(theme.Default(theme.Overrides{}))
		demoApp.RegisterScreen(coreapp.NewScreen(DemoURL, p.DemoScreen()).WithTitle("Speech Dictation Demo"), nil)
		demoHost := uihost.New(demoApp)
		app.Router().Get(DemoURL, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			doc, err := demoHost.RenderStaticPage(r.Context(), DemoURL)
			if err != nil {
				http.Error(w, "speech demo render failed", http.StatusInternalServerError)
				return
			}
			// Preserve GoFastr's strict CSP + Trusted Types while permitting same-origin gallery framing.
			w.Header().Set("Content-Security-Policy",
				"default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; worker-src 'self'; connect-src 'self'; object-src 'none'; form-action 'self'; frame-ancestors 'self'; base-uri 'none'; "+middleware.TrustedTypesDirectives())
			render.RespondHTML(w, render.HTML(doc))
		}))
	}
	return nil
}
