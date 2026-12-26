// Package speech wires on-device Whisper speech-to-text dictation on top of
// GoFastr's core-ui/compute worker and framework/ui's built-in dictate behaviour.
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

const (
	Name           = "speech"
	Version        = "0.1.0"
	RoutePrefix    = "/__gofastr/plugin/speech"
	WorkerName     = "speech-whisper"
	RuntimeFSName  = "speech-runtime"
	ModelsFSName   = "speech-models"
	DefaultModel   = "whisper-tiny.en"
	DemoURL        = "/speech"
	DefaultTimeout = 5 * time.Minute
)

func DefaultCapabilities() []string { return []string{"speech:transcribe"} }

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

// Plugin is the on-device Whisper speech-to-text plugin implementing [framework.Plugin].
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

func WithModels(fsys fs.FS) Option    { return func(p *Plugin) { p.models = fsys } }
func WithRuntime(fsys fs.FS) Option   { return func(p *Plugin) { p.runtime = fsys } }
func WithLanguage(lang string) Option { return func(p *Plugin) { p.language = lang } }
func WithCapabilities(caps ...string) Option {
	return func(p *Plugin) { p.capabilities = append([]string{}, caps...) }
}
func WithDemoPage() Option { return func(p *Plugin) { p.withDemoPage = true } }

func WithModel(model string) Option {
	return func(p *Plugin) {
		if model != "" {
			p.model = model
		}
	}
}

func WithTimeout(d time.Duration) Option {
	return func(p *Plugin) {
		if d > 0 || d == compute.NoTimeout {
			p.timeout = d
		}
	}
}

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

func (p *Plugin) Name() string                    { return Name }
func (p *Plugin) Capabilities() []string          { return append([]string{}, p.capabilities...) }
func (p *Plugin) DemoScreen() component.Component { return demoScreen{body: p.DemoView} }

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

func (p *Plugin) DataBlockJSON() ([]byte, error) {
	return json.Marshal(dictateDataBlock{
		Worker: p.workerName,
		Model:  p.model,
		Config: dictateWorkerConf{
			RuntimeBase: "/__gofastr/compute/" + p.runtimeFSName + "/",
			ModelsBase:  "/__gofastr/compute/" + p.modelsFSName + "/",
			Language:    p.language,
		},
	})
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

func allExist(fsys fs.FS, names ...string) bool {
	if isNilFS(fsys) {
		return false
	}
	for _, name := range names {
		if _, err := fs.Stat(fsys, name); err != nil {
			return false
		}
	}
	return true
}

func (p *Plugin) assetsReady() bool {
	if !allExist(p.models, p.model+"/config.json") {
		return false
	}
	if p.workerName != WorkerName {
		return true
	}
	return allExist(p.runtime,
		"transformers.web.min.js",
		"ort.webgpu.bundle.min.mjs",
		"ort-wasm-simd-threaded.mjs",
		"ort-wasm-simd-threaded.wasm",
	) && allExist(p.models,
		p.model+"/onnx/encoder_model_quantized.onnx",
		p.model+"/onnx/decoder_model_merged_quantized.onnx",
	)
}

func expectedWorkerTimeout(d time.Duration) (int64, bool) {
	if d == compute.NoTimeout {
		return 0, true
	}
	if d > 0 {
		return max(d.Milliseconds(), 1), true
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
	for i := range len(name) {
		c := name[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func checkComputeFS(name string, fsys fs.FS) error {
	if prev, ok := registeredFS[name]; ok {
		if !sameFS(prev, fsys) {
			return fmt.Errorf("speech: compute FS %q already registered with a different filesystem", name)
		}
		return nil
	}
	if _, ok := compute.LookupFS(name); ok {
		return fmt.Errorf("speech: compute FS %q already registered externally", name)
	}
	return nil
}

// Init implements [framework.Plugin].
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

	mountDemo, err := p.registerLocked(app, raw)
	if err != nil {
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
			w.Header().Set("Content-Security-Policy",
				"default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; worker-src 'self'; connect-src 'self'; object-src 'none'; form-action 'self'; frame-ancestors 'self'; base-uri 'none'; "+middleware.TrustedTypesDirectives())
			render.RespondHTML(w, render.HTML(doc))
		}))
	}
	return nil
}

func (p *Plugin) registerLocked(app *framework.App, raw []byte) (bool, error) {
	initMu.Lock()
	defer initMu.Unlock()

	if len(registeredBlock) > 0 && !bytes.Equal(registeredBlock, raw) {
		return false, errors.New("speech: already initialized with a different dictation config; only one speech configuration is supported per process")
	}
	if prev, ok := compute.LookupWorker(p.workerName); ok {
		wantMS, wantHas := expectedWorkerTimeout(p.timeout)
		gotMS, gotHas := prev.TimeoutMS()
		if !prev.Module() || prev.Hash() != sha256Hex(p.workerJS) || gotHas != wantHas || gotMS != wantMS {
			return false, fmt.Errorf("speech: compute worker %q already registered with conflicting script or options", p.workerName)
		}
	}
	if !isNilFS(p.runtime) {
		if err := checkComputeFS(p.runtimeFSName, p.runtime); err != nil {
			return false, err
		}
	}
	if err := checkComputeFS(p.modelsFSName, p.models); err != nil {
		return false, err
	}
	if !isNilFS(p.runtime) && p.runtimeFSName == p.modelsFSName && !sameFS(p.runtime, p.models) {
		return false, fmt.Errorf("speech: runtime and models FS share name %q with different filesystems", p.runtimeFSName)
	}

	compute.RegisterWorkerWithOptions(p.workerName, p.workerJS, compute.WorkerOptions{Module: true, Timeout: p.timeout})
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
			if ptr := activeDataBlock.Load(); ptr != nil {
				return *ptr
			}
			return nil
		})
	})

	if p.withDemoPage && app != nil && app.Router() != nil && !demoMounted[app.Router()] {
		demoMounted[app.Router()] = true
		return true, nil
	}
	return false, nil
}
