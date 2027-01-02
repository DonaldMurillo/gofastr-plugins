package speech

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/DonaldMurillo/gofastr/core-ui/compute"
	"github.com/DonaldMurillo/gofastr/core-ui/registry"
	"github.com/DonaldMurillo/gofastr/core-ui/widget"
	"github.com/DonaldMurillo/gofastr/framework"
)

var testFSSeq atomic.Uint64

func uniqueFSName(prefix string) string {
	return fmt.Sprintf("%s-%d", prefix, testFSSeq.Add(1))
}

func resetPluginStateForTest(t *testing.T) {
	t.Helper()
	initMu.Lock()
	registeredBlock = nil
	activeDataBlock.Store(nil)
	initMu.Unlock()
	t.Cleanup(func() {
		initMu.Lock()
		registeredBlock = nil
		activeDataBlock.Store(nil)
		initMu.Unlock()
	})
}

func TestInitRequiresModelsAndRuntime(t *testing.T) {
	if err := New().Init(nil); err == nil || !strings.Contains(err.Error(), "WithModels") {
		t.Fatalf("expected WithModels error, got %v", err)
	}
	var nilModels fstest.MapFS
	if err := New(WithModels(nilModels)).Init(nil); err == nil || !strings.Contains(err.Error(), "WithModels") {
		t.Fatalf("expected typed-nil WithModels error, got %v", err)
	}
	models := fstest.MapFS{"whisper-tiny.en/config.json": {Data: []byte(`{}`)}}
	if err := New(WithModels(models)).Init(nil); err == nil || !strings.Contains(err.Error(), "WithRuntime") {
		t.Fatalf("expected WithRuntime error, got %v", err)
	}
	var nilRuntime fstest.MapFS
	if err := New(WithModels(models), WithRuntime(nilRuntime)).Init(nil); err == nil || !strings.Contains(err.Error(), "WithRuntime") {
		t.Fatalf("expected typed-nil WithRuntime error, got %v", err)
	}
	runtime := fstest.MapFS{"transformers.web.min.js": {Data: []byte("export const env = {};")}}
	if err := New(WithModels(models), WithRuntime(runtime), WithModel("../escape")).Init(nil); err == nil || !strings.Contains(err.Error(), "invalid model") {
		t.Fatalf("expected invalid model error, got %v", err)
	}
}

func TestManifestValidatesAndDeclaresMicrophoneRequirement(t *testing.T) {
	m := New().Manifest()
	if err := m.Validate(); err != nil {
		t.Fatalf("Manifest.Validate(): %v", err)
	}
	if m.Title == "" {
		t.Fatal("manifest title is empty")
	}
	if !slices.Contains(m.HostRequirements, "permissions-policy:microphone") {
		t.Fatalf("manifest missing microphone requirement: %+v", m.HostRequirements)
	}
	if !slices.Contains(m.Capabilities, "speech:transcribe") {
		t.Fatalf("manifest missing speech:transcribe capability: %+v", m.Capabilities)
	}
}

func TestInitRegistersComputeWorkerFSAndDataBlock(t *testing.T) {
	resetPluginStateForTest(t)
	runtimeFS := fstest.MapFS{
		"transformers.web.min.js":     {Data: []byte("export const env = {};")},
		"ort-wasm-simd-threaded.wasm": {Data: []byte("\x00asm\x01\x00\x00\x00")},
	}
	modelsFS := fstest.MapFS{
		"whisper-base/config.json": {Data: []byte(`{"model_type":"whisper"}`)},
	}

	rtName := uniqueFSName("speech-unit-rt")
	mdName := uniqueFSName("speech-unit-md")
	p := New(
		WithRuntime(runtimeFS),
		WithModels(modelsFS),
		WithModel("whisper-base"),
		WithLanguage("es"),
		WithFSNames(rtName, mdName),
	)
	if err := p.Init(nil); err != nil {
		t.Fatalf("Init: %v", err)
	}

	// Verify compute worker options.
	asset, ok := compute.LookupWorker(WorkerName)
	if !ok {
		t.Fatalf("worker %q not registered", WorkerName)
	}
	if !asset.Module() {
		t.Fatal("whisper worker must be an ES module worker")
	}
	if timeoutMS, hasTimeout := asset.TimeoutMS(); !hasTimeout || timeoutMS != DefaultTimeout.Milliseconds() {
		t.Fatalf("TimeoutMS=(%d,%v) want (%d,true)", timeoutMS, hasTimeout, DefaultTimeout.Milliseconds())
	}

	// Verify compute FS serves runtime & model files with proper headers.
	recJS := httptest.NewRecorder()
	widget.ServeComputeAsset(recJS, httptest.NewRequest(http.MethodGet, "/__gofastr/compute/"+rtName+"/transformers.web.min.js", nil))
	if recJS.Code != http.StatusOK {
		t.Fatalf("runtime js status=%d", recJS.Code)
	}
	if ct := recJS.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("runtime js Content-Type=%q", ct)
	}
	if csp := recJS.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "wasm-unsafe-eval") {
		t.Fatalf("runtime js CSP=%q", csp)
	}

	recWASM := httptest.NewRecorder()
	widget.ServeComputeAsset(recWASM, httptest.NewRequest(http.MethodGet, "/__gofastr/compute/"+rtName+"/ort-wasm-simd-threaded.wasm", nil))
	if recWASM.Code != http.StatusOK || recWASM.Header().Get("Content-Type") != "application/wasm" {
		t.Fatalf("runtime wasm status=%d ct=%q", recWASM.Code, recWASM.Header().Get("Content-Type"))
	}

	recModel := httptest.NewRecorder()
	widget.ServeComputeAsset(recModel, httptest.NewRequest(http.MethodGet, "/__gofastr/compute/"+mdName+"/whisper-base/config.json", nil))
	if recModel.Code != http.StatusOK || !strings.Contains(recModel.Body.String(), "whisper") {
		t.Fatalf("model config status=%d body=%q", recModel.Code, recModel.Body.String())
	}

	// Verify #gofastr-dictate JSON payload AND actual registry.DataBlocksHTML registration.
	raw, err := p.DataBlockJSON()
	if err != nil {
		t.Fatalf("DataBlockJSON: %v", err)
	}
	var got dictateDataBlock
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal DataBlockJSON: %v", err)
	}
	if got.Worker != WorkerName || got.Model != "whisper-base" || got.Config.Language != "es" {
		t.Fatalf("unexpected data block: %+v", got)
	}
	if got.Config.RuntimeBase != "/__gofastr/compute/"+rtName+"/" ||
		got.Config.ModelsBase != "/__gofastr/compute/"+mdName+"/" {
		t.Fatalf("unexpected bases: %+v", got.Config)
	}
	blocksHTML := string(registry.DataBlocksHTML())
	if !strings.Contains(blocksHTML, `id="gofastr-dictate"`) || !strings.Contains(blocksHTML, `"model":"whisper-base"`) {
		t.Fatalf("registry.DataBlocksHTML missing gofastr-dictate block: %s", blocksHTML)
	}
}

var (
	confineOnce sync.Once
	confineBase string
	confineErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	closeSharedSpeechChrome()
	if confineBase != "" {
		_ = os.RemoveAll(confineBase)
	}
	os.Exit(code)
}

func TestInitConfinesDirFSSymlinks(t *testing.T) {
	resetPluginStateForTest(t)
	confineOnce.Do(func() {
		confineBase, confineErr = os.MkdirTemp("", "speech-confine-*")
	})
	if confineErr != nil {
		t.Fatalf("mkdirtemp: %v", confineErr)
	}
	outside := filepath.Join(confineBase, "outside")
	runtimeDir := filepath.Join(confineBase, "runtime")
	modelsDir := filepath.Join(confineBase, "models")
	for _, d := range []string{outside, runtimeDir, filepath.Join(modelsDir, "whisper-tiny.en")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	secretPath := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secretPath, []byte("top-secret"), 0o600); err != nil {
		t.Fatalf("write secret: %v", err)
	}
	if err := os.WriteFile(filepath.Join(runtimeDir, "transformers.web.min.js"), []byte("export const env = {};"), 0o644); err != nil {
		t.Fatalf("write runtime: %v", err)
	}
	if err := os.WriteFile(filepath.Join(modelsDir, "whisper-tiny.en", "config.json"), []byte(`{}`), 0o644); err != nil {
		t.Fatalf("write model: %v", err)
	}
	linkPath := filepath.Join(modelsDir, "escape.txt")
	_ = os.Remove(linkPath)
	if err := os.Symlink(secretPath, linkPath); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	confineRT := uniqueFSName("speech-confine-rt")
	confineMD := uniqueFSName("speech-confine-md")
	p := New(
		WithRuntime(os.DirFS(runtimeDir)),
		WithModels(os.DirFS(modelsDir)),
		WithFSNames(confineRT, confineMD),
	)
	if err := p.Init(nil); err != nil {
		t.Fatalf("Init: %v", err)
	}
	rec := httptest.NewRecorder()
	widget.ServeComputeAsset(rec, httptest.NewRequest(http.MethodGet, "/__gofastr/compute/"+confineMD+"/escape.txt", nil))
	if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), "top-secret") {
		t.Fatalf("symlink escaped confinement: status=%d body=%q", rec.Code, rec.Body.String())
	}
}

func TestInitRejectsConflictingConfigAndFS(t *testing.T) {
	resetPluginStateForTest(t)
	rt1 := fstest.MapFS{"transformers.web.min.js": {Data: []byte("export const env = {};")}}
	md1 := fstest.MapFS{"whisper-tiny.en/config.json": {Data: []byte(`{}`)}}
	md2 := fstest.MapFS{"whisper-tiny.en/config.json": {Data: []byte(`{"other":true}`)}}

	rtName := uniqueFSName("speech-conflict-rt")
	mdName := uniqueFSName("speech-conflict-md")
	app := framework.NewApp(framework.WithConfig(framework.AppConfig{Name: "SpeechConflictTest"}))

	p1 := New(WithRuntime(rt1), WithModels(md1), WithFSNames(rtName, mdName), WithDemoPage())
	if err := p1.Init(app); err != nil {
		t.Fatalf("first Init: %v", err)
	}
	// Identical config + identical FS + same app (WithDemoPage) must remain idempotent without panicking.
	pSame := New(WithRuntime(rt1), WithModels(md1), WithFSNames(rtName, mdName), WithDemoPage())
	if err := pSame.Init(app); err != nil {
		t.Fatalf("idempotent Init(app): %v", err)
	}
	// Conflicting timeout on the same worker must return an error instead of panicking or deadlocking.
	pDiffTimeout := New(WithRuntime(rt1), WithModels(md1), WithFSNames(rtName, mdName), WithTimeout(10*time.Second))
	if err := pDiffTimeout.Init(nil); err == nil || !strings.Contains(err.Error(), "conflicting script or options") {
		t.Fatalf("expected conflicting timeout error, got %v", err)
	}
	// Conflicting FS under same name must return an error without panicking.
	pDiffFS := New(WithRuntime(rt1), WithModels(md2), WithFSNames(rtName, mdName))
	if err := pDiffFS.Init(nil); err == nil || !strings.Contains(err.Error(), "different filesystem") {
		t.Fatalf("expected conflicting FS error, got %v", err)
	}
	// Conflicting config must return an error without overwriting the first config.
	pDiffCfg := New(WithRuntime(rt1), WithModels(md2), WithModel("whisper-base"), WithFSNames(uniqueFSName("speech-c2-rt"), uniqueFSName("speech-c2-md")))
	if err := pDiffCfg.Init(nil); err == nil || !strings.Contains(err.Error(), "different dictation config") {
		t.Fatalf("expected conflicting config error, got %v", err)
	}
	if blocks := string(registry.DataBlocksHTML()); !strings.Contains(blocks, `"model":"whisper-tiny.en"`) {
		t.Fatalf("first config was clobbered: %s", blocks)
	}

	// Externally registered compute FS name must return an error instead of panicking.
	extName := uniqueFSName("speech-ext-fs")
	compute.RegisterFS(extName, fstest.MapFS{"x": {Data: []byte("1")}})
	resetPluginStateForTest(t)
	pExt := New(WithRuntime(rt1), WithModels(md1), WithFSNames(extName, uniqueFSName("speech-ext-md")))
	if err := pExt.Init(nil); err == nil || !strings.Contains(err.Error(), "registered externally") {
		t.Fatalf("expected externally registered FS error, got %v", err)
	}
}

func TestDemoPageCSPPreservesTrustedTypesAndSetupState(t *testing.T) {
	resetPluginStateForTest(t)
	app := framework.NewApp(framework.WithConfig(framework.AppConfig{Name: "SpeechCSPTest"}))
	p := New(
		WithRuntime(fstest.MapFS{}),
		WithModels(fstest.MapFS{}),
		WithFSNames(uniqueFSName("speech-empty-rt"), uniqueFSName("speech-empty-md")),
		WithDemoPage(),
	)
	app.RegisterPlugin(p)
	if err := app.InitPlugins(); err != nil {
		t.Fatalf("InitPlugins: %v", err)
	}
	rec := httptest.NewRecorder()
	app.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, DemoURL, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status=%d", DemoURL, rec.Code)
	}
	csp := rec.Header().Get("Content-Security-Policy")
	for _, want := range []string{
		"object-src 'none'",
		"form-action 'self'",
		"base-uri 'none'",
		"frame-ancestors 'self'",
		"require-trusted-types-for 'script'",
		"trusted-types gofastr",
	} {
		if !strings.Contains(csp, want) {
			t.Errorf("%s CSP missing %q: %s", DemoURL, want, csp)
		}
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Whisper runtime and model weights not installed") {
		t.Errorf("empty-asset demo page missing setup callout")
	}
	if !strings.Contains(body, `id="speech-custom-trigger"`) || !strings.Contains(body, "disabled") {
		t.Errorf("empty-asset demo page should disable dictation controls")
	}
}
