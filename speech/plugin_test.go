package speech

import (
	"context"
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

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	coreapp "github.com/DonaldMurillo/gofastr/core-ui/app"
	"github.com/DonaldMurillo/gofastr/core-ui/compute"
	"github.com/DonaldMurillo/gofastr/core-ui/registry"
	"github.com/DonaldMurillo/gofastr/core-ui/widget"
	"github.com/DonaldMurillo/gofastr/core/middleware"
	"github.com/DonaldMurillo/gofastr/core/router"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/static"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
)

var (
	testFSSeq   atomic.Uint64
	confineOnce sync.Once
	confineBase string
	confineErr  error
)

func uniqueFSName(prefix string) string { return fmt.Sprintf("%s-%d", prefix, testFSSeq.Add(1)) }

func resetPluginStateForTest(t *testing.T) {
	t.Helper()
	clear := func() { initMu.Lock(); registeredBlock = nil; activeDataBlock.Store(nil); initMu.Unlock() }
	clear()
	t.Cleanup(clear)
}

func TestMain(m *testing.M) {
	code := m.Run()
	if confineBase != "" {
		_ = os.RemoveAll(confineBase)
	}
	os.Exit(code)
}

func TestInitRequiresModelsAndRuntime(t *testing.T) {
	var nilFS fstest.MapFS
	models := fstest.MapFS{"whisper-tiny.en/config.json": {Data: []byte(`{}`)}}
	runtime := fstest.MapFS{"transformers.web.min.js": {Data: []byte("export const env = {};")}}
	for _, tc := range []struct {
		opts []Option
		want string
	}{
		{nil, "WithModels"},
		{[]Option{WithModels(nilFS)}, "WithModels"},
		{[]Option{WithModels(models)}, "WithRuntime"},
		{[]Option{WithModels(models), WithRuntime(nilFS)}, "WithRuntime"},
		{[]Option{WithModels(models), WithRuntime(runtime), WithModel("../escape")}, "invalid model"},
	} {
		if err := New(tc.opts...).Init(nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("expected %q error, got %v", tc.want, err)
		}
	}
}

func TestManifestValidatesAndDeclaresMicrophoneRequirement(t *testing.T) {
	m := New().Manifest()
	if err := m.Validate(); err != nil {
		t.Fatalf("Manifest.Validate(): %v", err)
	}
	if m.Title == "" || !slices.Contains(m.HostRequirements, "permissions-policy:microphone") || !slices.Contains(m.Capabilities, "speech:transcribe") {
		t.Fatalf("unexpected manifest: %+v", m)
	}
}

func TestInitRegistersComputeWorkerFSAndDataBlock(t *testing.T) {
	resetPluginStateForTest(t)
	runtimeFS := fstest.MapFS{
		"transformers.web.min.js":     {Data: []byte("export const env = {};")},
		"ort-wasm-simd-threaded.wasm": {Data: []byte("\x00asm\x01\x00\x00\x00")},
	}
	modelsFS := fstest.MapFS{"whisper-base/config.json": {Data: []byte(`{"model_type":"whisper"}`)}}
	rtName, mdName := uniqueFSName("speech-unit-rt"), uniqueFSName("speech-unit-md")
	p := New(WithRuntime(runtimeFS), WithModels(modelsFS), WithModel("whisper-base"), WithLanguage("es"), WithFSNames(rtName, mdName))
	if err := p.Init(nil); err != nil {
		t.Fatalf("Init: %v", err)
	}

	asset, ok := compute.LookupWorker(WorkerName)
	if !ok || !asset.Module() {
		t.Fatalf("worker %q missing or not ES module", WorkerName)
	}
	if ms, has := asset.TimeoutMS(); !has || ms != DefaultTimeout.Milliseconds() {
		t.Fatalf("TimeoutMS=(%d,%v) want (%d,true)", ms, has, DefaultTimeout.Milliseconds())
	}

	serve := func(path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		widget.ServeComputeAsset(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	if rec := serve("/__gofastr/compute/" + rtName + "/transformers.web.min.js"); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Header().Get("Content-Type"), "javascript") ||
		!strings.Contains(rec.Header().Get("Content-Security-Policy"), "wasm-unsafe-eval") {
		t.Fatalf("runtime js status=%d ct=%q csp=%q", rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("Content-Security-Policy"))
	}
	if rec := serve("/__gofastr/compute/" + rtName + "/ort-wasm-simd-threaded.wasm"); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/wasm" {
		t.Fatalf("runtime wasm status=%d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if rec := serve("/__gofastr/compute/" + mdName + "/whisper-base/config.json"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "whisper") {
		t.Fatalf("model config status=%d body=%q", rec.Code, rec.Body.String())
	}

	raw, err := p.DataBlockJSON()
	if err != nil {
		t.Fatalf("DataBlockJSON: %v", err)
	}
	var got dictateDataBlock
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal DataBlockJSON: %v", err)
	}
	if got.Worker != WorkerName || got.Model != "whisper-base" || got.Config.Language != "es" ||
		got.Config.RuntimeBase != "/__gofastr/compute/"+rtName+"/" || got.Config.ModelsBase != "/__gofastr/compute/"+mdName+"/" {
		t.Fatalf("unexpected data block: %+v", got)
	}
	if html := string(registry.DataBlocksHTML()); !strings.Contains(html, `id="gofastr-dictate"`) || !strings.Contains(html, `"model":"whisper-base"`) {
		t.Fatalf("registry.DataBlocksHTML missing gofastr-dictate block: %s", html)
	}
}

func TestInitConfinesDirFSSymlinks(t *testing.T) {
	resetPluginStateForTest(t)
	confineOnce.Do(func() { confineBase, confineErr = os.MkdirTemp("", "speech-confine-*") })
	if confineErr != nil {
		t.Fatalf("mkdirtemp: %v", confineErr)
	}
	outside, runtimeDir, modelsDir := filepath.Join(confineBase, "outside"), filepath.Join(confineBase, "runtime"), filepath.Join(confineBase, "models")
	for _, d := range []string{outside, runtimeDir, filepath.Join(modelsDir, "whisper-tiny.en")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}
	secretPath := filepath.Join(outside, "secret.txt")
	for path, data := range map[string][]byte{
		secretPath: []byte("top-secret"),
		filepath.Join(runtimeDir, "transformers.web.min.js"):    []byte("export const env = {};"),
		filepath.Join(modelsDir, "whisper-tiny.en/config.json"): []byte(`{}`),
	} {
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
	}
	linkPath := filepath.Join(modelsDir, "escape.txt")
	_ = os.Remove(linkPath)
	if err := os.Symlink(secretPath, linkPath); err != nil {
		t.Skipf("symlink creation unavailable: %v", err)
	}

	confineRT, confineMD := uniqueFSName("speech-confine-rt"), uniqueFSName("speech-confine-md")
	if err := New(WithRuntime(os.DirFS(runtimeDir)), WithModels(os.DirFS(modelsDir)), WithFSNames(confineRT, confineMD)).Init(nil); err != nil {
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
	rtName, mdName := uniqueFSName("speech-conflict-rt"), uniqueFSName("speech-conflict-md")
	app := framework.NewApp(framework.WithConfig(framework.AppConfig{Name: "SpeechConflictTest"}))

	for i := range 2 {
		if err := New(WithRuntime(rt1), WithModels(md1), WithFSNames(rtName, mdName), WithDemoPage()).Init(app); err != nil {
			t.Fatalf("Init #%d: %v", i+1, err)
		}
	}
	for _, tc := range []struct {
		p    *Plugin
		want string
	}{
		{New(WithRuntime(rt1), WithModels(md1), WithFSNames(rtName, mdName), WithTimeout(10*time.Second)), "conflicting script or options"},
		{New(WithRuntime(rt1), WithModels(md2), WithFSNames(rtName, mdName)), "different filesystem"},
		{New(WithRuntime(rt1), WithModels(md2), WithModel("whisper-base"), WithFSNames(uniqueFSName("speech-c2-rt"), uniqueFSName("speech-c2-md"))), "different dictation config"},
	} {
		if err := tc.p.Init(nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("expected %q, got %v", tc.want, err)
		}
	}
	if blocks := string(registry.DataBlocksHTML()); !strings.Contains(blocks, `"model":"whisper-tiny.en"`) {
		t.Fatalf("first config was clobbered: %s", blocks)
	}

	extName := uniqueFSName("speech-ext-fs")
	compute.RegisterFS(extName, fstest.MapFS{"x": {Data: []byte("1")}})
	resetPluginStateForTest(t)
	if err := New(WithRuntime(rt1), WithModels(md1), WithFSNames(extName, uniqueFSName("speech-ext-md"))).Init(nil); err == nil || !strings.Contains(err.Error(), "registered externally") {
		t.Fatalf("expected externally registered FS error, got %v", err)
	}
}

func TestDemoPageCSPPreservesTrustedTypesAndSetupState(t *testing.T) {
	resetPluginStateForTest(t)
	app := framework.NewApp(framework.WithConfig(framework.AppConfig{Name: "SpeechCSPTest"}))
	app.RegisterPlugin(New(WithRuntime(fstest.MapFS{}), WithModels(fstest.MapFS{}), WithFSNames(uniqueFSName("speech-empty-rt"), uniqueFSName("speech-empty-md")), WithDemoPage()))
	if err := app.InitPlugins(); err != nil {
		t.Fatalf("InitPlugins: %v", err)
	}
	rec := httptest.NewRecorder()
	app.Router().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, DemoURL, nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s status=%d", DemoURL, rec.Code)
	}
	csp := rec.Header().Get("Content-Security-Policy")
	for _, want := range []string{"object-src 'none'", "form-action 'self'", "base-uri 'none'", "frame-ancestors 'self'", "require-trusted-types-for 'script'", "trusted-types gofastr"} {
		if !strings.Contains(csp, want) {
			t.Errorf("%s CSP missing %q: %s", DemoURL, want, csp)
		}
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Whisper runtime and model weights not installed") || !strings.Contains(body, `id="speech-custom-trigger"`) || !strings.Contains(body, "disabled") {
		t.Errorf("empty-asset demo page missing setup callout or disabled controls")
	}
}

const stubSpeechWorkerJS = `self.onmessage = async (event) => {
  const { id, fn, payload } = event.data || {};
  if (fn !== 'transcribe') return self.postMessage({ id, ok: false, error: 'unexpected fn' });
  const res = await fetch(((payload && payload.config) || {}).modelsBase + payload.model + '/config.json');
  if (!res.ok) return self.postMessage({ id, ok: false, error: 'model missing: ' + res.status });
  const meta = await res.json();
  const samples = payload.audio instanceof ArrayBuffer ? new Float32Array(payload.audio) : null;
  if (!samples || samples.length === 0) return self.postMessage({ id, ok: false, error: 'empty audio' });
  self.postMessage({ id, ok: true, result: { text: 'hello from ' + meta.tag } });
};`

const mockTransformersJS = `export const env = { allowRemoteModels: true, allowLocalModels: false, useBrowserCache: true, useWasmCache: true, localModelPath: '', backends: { onnx: { wasm: {} } } };
let loads = 0, running = false;
export async function pipeline(task, model, opts) {
  loads++;
  if (opts && typeof opts.progress_callback === 'function') opts.progress_callback({ status: 'download', file: 'config.json', progress: 50 });
  await new Promise((r) => setTimeout(r, 40));
  const res = await fetch(env.localModelPath + model + '/config.json');
  if (!res.ok) throw new Error('config fetch failed: ' + res.status);
  const cfg = await res.json();
  return async (samples, callOpts) => {
    if (running) throw new Error('Session already started');
    running = true;
    try {
      await new Promise((r) => setTimeout(r, 30));
      return { text: 'mock-whisper ' + cfg.tag + ' loads=' + loads + ' samples=' + samples.length + (callOpts && callOpts.language ? ' lang=' + callOpts.language : '') };
    } finally { running = false; }
  };
}`

func mockRuntimeFS() fstest.MapFS {
	return fstest.MapFS{
		"transformers.web.min.js":     {Data: []byte(mockTransformersJS)},
		"ort.webgpu.bundle.min.mjs":   {Data: []byte("export default {};")},
		"ort-wasm-simd-threaded.mjs":  {Data: []byte("export default {};")},
		"ort-wasm-simd-threaded.wasm": {Data: []byte("\x00asm\x01\x00\x00\x00")},
	}
}

func mockModelsFS(model, tag string) fstest.MapFS {
	return fstest.MapFS{
		model + "/config.json":                              {Data: []byte(`{"tag":"` + tag + `"}`)},
		model + "/onnx/encoder_model_quantized.onnx":        {Data: []byte("stub")},
		model + "/onnx/decoder_model_merged_quantized.onnx": {Data: []byte("stub")},
	}
}

func newChromeContext(t *testing.T, extraFlags ...chromedp.ExecAllocatorOption) (context.Context, context.CancelFunc) {
	t.Helper()
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.WSURLReadTimeout(60*time.Second), chromedp.WindowSize(1280, 900),
		chromedp.Flag("headless", true), chromedp.Flag("disable-gpu", true), chromedp.Flag("no-sandbox", true),
		chromedp.Flag("use-fake-ui-for-media-stream", true), chromedp.Flag("use-fake-device-for-media-stream", true),
		chromedp.Flag("autoplay-policy", "no-user-gesture-required"),
	)
	allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(), append(opts, extraFlags...)...)
	ctx, cancel := chromedp.NewContext(allocCtx)
	tctx, tcancel := context.WithTimeout(ctx, 90*time.Second)
	return tctx, func() { tcancel(); cancel(); allocCancel() }
}

func startSpeechDemoServer(t *testing.T, p *Plugin) *httptest.Server {
	t.Helper()
	if err := p.Init(nil); err != nil {
		t.Fatalf("Init: %v", err)
	}
	coreApp := coreapp.NewApp("SpeechPluginTest")
	coreApp.RegisterScreen(coreapp.NewScreen("/", p.DemoScreen()).WithTitle("Speech Demo"), nil)
	r := router.New()
	uihost.New(coreApp).Mount(r)
	srv := httptest.NewServer(middleware.SecurityHeaders(middleware.SecurityHeadersConfig{
		PermissionsPolicy: "geolocation=(), microphone=(self), camera=()",
	})(r))
	t.Cleanup(srv.Close)
	return srv
}

func evalAsyncJSON(t *testing.T, ctx context.Context, url, readyExpr, jsBody string, out any, pollOpts ...chromedp.PollOption) {
	t.Helper()
	script := `window.__sr = 'pending'; (async () => { ` + jsBody + ` })().then((r) => { window.__sr = r; }, (e) => { window.__sr = 'ERROR:' + e.message; });`
	if err := chromedp.Do(ctx,
		chromedp.Navigate(url),
		chromedp.Poll[chromedp.Void](readyExpr),
		chromedp.Evaluate[chromedp.Void](script),
		chromedp.Poll[chromedp.Void](`window.__sr !== 'pending'`, pollOpts...),
	); err != nil {
		t.Fatalf("chromedp: %v", err)
	}
	raw, err := chromedp.Run(ctx, chromedp.Evaluate[string](`window.__sr`))
	if err != nil {
		t.Fatalf("chromedp eval: %v", err)
	}
	if err := json.Unmarshal([]byte(raw), out); err != nil {
		t.Fatalf("result JSON %q: %v", raw, err)
	}
}

func TestSpeechPluginDemoE2E(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping browser E2E under -short")
	}
	resetPluginStateForTest(t)
	p := New(WithModels(fstest.MapFS{"whisper-tiny.en/config.json": {Data: []byte(`{"tag":"plugin-ok"}`)}}),
		withWorkerOverride("speech-whisper-stub", []byte(stubSpeechWorkerJS)),
		WithFSNames(uniqueFSName("speech-demo-rt"), uniqueFSName("speech-demo-md")))
	srv := startSpeechDemoServer(t, p)
	ctx, cancel := newChromeContext(t)
	defer cancel()

	var got struct {
		Value, State, CustomValue, CustomState, RecordingBadge, IdleBadge, CustomLog, Live string
		CustomCount                                                                        int
		IconSpanPreserved                                                                  bool
	}
	evalAsyncJSON(t, ctx, srv.URL+"/",
		`window.__gofastr && window.__gofastr.loadedModules && window.__gofastr.loadedModules.dictate && window.__gofastr.loadedModules['speech-demo-custom']`,
		`const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const waitFor = async (pred, tries = 120, ms = 50) => { for (let i = 0; i < tries && !pred(); i++) await sleep(ms); if (!pred()) throw new Error('waitFor timed out'); };
const field = document.getElementById('speech-notes'), btn = document.querySelector('[data-cui-dictate-trigger="speech-notes"]');
const customField = document.getElementById('speech-custom'), customBtn = document.getElementById('speech-custom-trigger');
const customCount = document.querySelectorAll('[data-cui-dictate-trigger="speech-custom"]').length;
btn.click(); await waitFor(() => field.getAttribute('data-state') === 'recording'); await sleep(250);
btn.click(); await waitFor(() => field.getAttribute('data-state') === 'idle' || field.getAttribute('data-state') === 'error'); await sleep(60);
customBtn.click(); await waitFor(() => customField.getAttribute('data-state') === 'recording');
const recordingBadge = (document.getElementById('speech-custom-state') || {}).textContent || '';
await sleep(250); customBtn.click(); await waitFor(() => customField.getAttribute('data-state') === 'idle' || customField.getAttribute('data-state') === 'error'); await sleep(60);
const logEl = document.querySelector('#speech-custom-log code') || document.querySelector('#speech-custom-log pre');
return JSON.stringify({
  value: field.value, state: field.getAttribute('data-state'), customCount,
  customValue: customField.value, customState: customField.getAttribute('data-state'), recordingBadge,
  idleBadge: (document.getElementById('speech-custom-state') || {}).textContent || '',
  customLog: logEl ? logEl.textContent : '', iconSpanPreserved: !!customBtn.querySelector('.fui-button__icon svg'),
  live: (document.getElementById('cui-dictate-status') || {}).textContent || '',
});`, &got)

	if got.CustomCount != 1 || got.State != "idle" || got.Value != "hello from plugin-ok" ||
		got.CustomState != "idle" || got.RecordingBadge != "recording" || got.IdleBadge != "idle" ||
		!strings.HasPrefix(got.CustomValue, "[") || !strings.Contains(got.CustomValue, "] hello from plugin-ok") ||
		!strings.Contains(got.CustomLog, "intercepted (preventDefault)") || !got.IconSpanPreserved {
		t.Fatalf("unexpected demo E2E result: %+v", got)
	}
}

func TestWhisperWorkerContractE2E(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping browser E2E under -short")
	}
	resetPluginStateForTest(t)
	app := framework.NewApp(
		framework.WithConfig(framework.AppConfig{Name: "SpeechContractTest"}),
		framework.WithSecurityHeaders(middleware.SecurityHeadersConfig{PermissionsPolicy: "geolocation=(), microphone=(self), camera=()"}),
	)
	app.RegisterPlugin(New(WithRuntime(mockRuntimeFS()), WithModels(mockModelsFS("whisper-base", "real-worker")),
		WithModel("whisper-base"), WithLanguage("es"), WithDemoPage(),
		WithFSNames(uniqueFSName("speech-contract-rt"), uniqueFSName("speech-contract-md"))))
	if err := app.InitPlugins(); err != nil {
		t.Fatalf("InitPlugins: %v", err)
	}
	uihost.New(coreapp.NewApp("SpeechContractHost")).Mount(app.Router())
	srv := httptest.NewServer(app.Router())
	t.Cleanup(srv.Close)

	resp, err := http.Get(srv.URL + DemoURL)
	if err != nil {
		t.Fatalf("GET %s: %v", DemoURL, err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(resp.Header.Get("Permissions-Policy"), "microphone=(self)") || resp.Header.Get("Set-Cookie") != "" {
		t.Fatalf("demo headers status=%d pp=%q set-cookie=%q", resp.StatusCode, resp.Header.Get("Permissions-Policy"), resp.Header.Get("Set-Cookie"))
	}

	ctx, cancel := newChromeContext(t)
	defer cancel()
	var got struct {
		BadRuntimeErr, BadModelsErr, BadModelErr, MissingModelErr, R1, R2, DemoVal, DemoState string
	}
	evalAsyncJSON(t, ctx, srv.URL+DemoURL,
		`window.__gofastr && window.__gofastr.loadedModules && window.__gofastr.loadedModules.dictate`,
		`const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const c = window.__gofastr.compute, cfg = JSON.parse(document.getElementById('gofastr-dictate').textContent);
const errOf = async (p) => { try { await c.task(cfg.worker, 'transcribe', p); return ''; } catch (e) { return e.message; } };
const a = () => new Float32Array([0.1, 0.2]).buffer;
const badRuntimeErr = await errOf({ audio: a(), model: 'whisper-base', config: { runtimeBase: 'https://evil.example/', modelsBase: cfg.config.modelsBase } });
const badModelsErr = await errOf({ audio: a(), model: 'whisper-base', config: { runtimeBase: cfg.config.runtimeBase, modelsBase: '/__gofastr/compute/.' } });
const badModelErr = await errOf({ audio: a(), model: '../etc/passwd', config: cfg.config });
const missingModelErr = await errOf({ audio: a(), model: 'does-not-exist', config: cfg.config });
const a1 = new Float32Array([0.1, 0.2, 0.3]), a2 = new Float32Array([0.4, 0.5, 0.6]);
const [r1, r2] = await Promise.all([
  c.task(cfg.worker, 'transcribe', { audio: a1.buffer, model: 'whisper-base', language: 'es', config: cfg.config }, { transfer: [a1.buffer] }),
  c.task(cfg.worker, 'transcribe', { audio: a2.buffer, model: 'whisper-base', language: 'es', config: cfg.config }, { transfer: [a2.buffer] }),
]);
const field = document.getElementById('speech-notes'), btn = document.querySelector('[data-cui-dictate-trigger="speech-notes"]');
btn.click(); for (let i = 0; i < 60 && field.getAttribute('data-state') !== 'recording'; i++) await sleep(25);
await sleep(250); btn.click(); for (let i = 0; i < 60 && field.getAttribute('data-state') !== 'idle' && field.getAttribute('data-state') !== 'error'; i++) await sleep(50);
return JSON.stringify({ badRuntimeErr, badModelsErr, badModelErr, missingModelErr, r1: r1.text, r2: r2.text, demoVal: field.value, demoState: field.getAttribute('data-state') });`, &got)

	if !strings.Contains(got.BadRuntimeErr, "invalid config.runtimeBase") ||
		!strings.Contains(got.BadModelsErr, "invalid config.modelsBase") ||
		!strings.Contains(got.BadModelErr, "invalid model name") ||
		!strings.Contains(got.MissingModelErr, "404") ||
		!strings.Contains(got.R1, "loads=2") || !strings.Contains(got.R2, "loads=2") || !strings.Contains(got.R1, "lang=es") ||
		got.DemoState != "idle" || !strings.Contains(got.DemoVal, "mock-whisper real-worker loads=2") {
		t.Fatalf("unexpected contract result: %+v", got)
	}
}

func TestRealWhisperWASMTranscriptionE2E(t *testing.T) {
	runtimeDir, modelDir, wavPath := os.Getenv("GOFASTR_SPEECH_RUNTIME_DIR"), os.Getenv("GOFASTR_SPEECH_MODEL_DIR"), os.Getenv("GOFASTR_SPEECH_WAV")
	if runtimeDir == "" || modelDir == "" || wavPath == "" {
		t.Skip("set GOFASTR_SPEECH_RUNTIME_DIR, GOFASTR_SPEECH_MODEL_DIR, and GOFASTR_SPEECH_WAV to run real Whisper WASM E2E")
	}
	resetPluginStateForTest(t)
	srv := startSpeechDemoServer(t, New(WithRuntime(os.DirFS(runtimeDir)), WithModels(os.DirFS(modelDir)),
		WithFSNames(uniqueFSName("speech-real-rt"), uniqueFSName("speech-real-md"))))
	ctx, cancel := newChromeContext(t,
		chromedp.Flag("use-file-for-fake-audio-capture", wavPath),
		chromedp.Flag("host-resolver-rules", "MAP * ~NOTFOUND, EXCLUDE 127.0.0.1, EXCLUDE localhost"),
	)
	defer cancel()

	var extMu sync.Mutex
	var externalURLs []string
	if err := chromedp.Listen(ctx, func(ev any) {
		if req, ok := ev.(*network.EventRequestWillBeSent); ok {
			u := req.Request.URL
			if (strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")) && u != srv.URL && !strings.HasPrefix(u, srv.URL+"/") {
				extMu.Lock()
				externalURLs = append(externalURLs, u)
				extMu.Unlock()
			}
		}
	}); err != nil {
		t.Fatalf("chromedp.Listen: %v", err)
	}
	if _, err := chromedp.Call(ctx, network.Enable, network.EnableParams{}); err != nil {
		t.Fatalf("network.Enable: %v", err)
	}

	var got struct{ Value, State, Live string }
	evalAsyncJSON(t, ctx, srv.URL+"/",
		`window.__gofastr && window.__gofastr.loadedModules && window.__gofastr.loadedModules.dictate`,
		`const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const field = document.getElementById('speech-notes'), btn = document.querySelector('[data-cui-dictate-trigger="speech-notes"]');
btn.click(); await sleep(2200); btn.click();
for (let i = 0; i < 600 && field.getAttribute('data-state') !== 'idle' && field.getAttribute('data-state') !== 'error'; i++) await sleep(100);
await sleep(100);
return JSON.stringify({ value: field.value, state: field.getAttribute('data-state'), live: (document.getElementById('cui-dictate-status') || {}).textContent || '' });`,
		&got, chromedp.WithPollingTimeout(65*time.Second))

	extMu.Lock()
	leaked := append([]string(nil), externalURLs...)
	extMu.Unlock()
	if len(leaked) > 0 {
		t.Fatalf("unexpected external requests during offline Whisper run: %v", leaked)
	}
	t.Logf("real Whisper output: state=%q value=%q live=%q", got.State, got.Value, got.Live)
	if got.State != "idle" || !strings.Contains(strings.ToLower(got.Value), "hello") {
		t.Fatalf("expected Whisper transcript containing 'hello', got %+v", got)
	}
}

func TestWhisperWorkerStaticExportWithBasePathE2E(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping browser E2E under -short")
	}
	resetPluginStateForTest(t)
	p := New(WithRuntime(mockRuntimeFS()), WithModels(mockModelsFS("whisper-tiny.en", "docs-base")),
		WithFSNames(uniqueFSName("speech-bp-rt"), uniqueFSName("speech-bp-md")))
	if err := p.Init(nil); err != nil {
		t.Fatalf("Init: %v", err)
	}
	app := coreapp.NewApp("SpeechBasePathSSG")
	app.RegisterScreen(coreapp.NewScreen("/", p.DemoScreen()).WithTitle("Speech Static"), nil)
	out := t.TempDir()
	if _, err := (&static.Builder{Host: uihost.New(app), OutDir: out, BasePath: "/docs"}).Build(context.Background()); err != nil {
		t.Fatalf("static Build: %v", err)
	}
	mux := http.NewServeMux()
	mux.Handle("/docs/", http.StripPrefix("/docs/", http.FileServer(http.Dir(out))))
	srv := httptest.NewServer(middleware.SecurityHeaders(middleware.SecurityHeadersConfig{
		PermissionsPolicy: "geolocation=(), microphone=(self), camera=()",
	})(mux))
	t.Cleanup(srv.Close)

	ctx, cancel := newChromeContext(t)
	defer cancel()
	var got struct{ Value, State, Live string }
	evalAsyncJSON(t, ctx, srv.URL+"/docs/",
		`window.__gofastr && window.__gofastr.loadedModules && window.__gofastr.loadedModules.dictate`,
		`const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const waitFor = async (pred, tries = 120, ms = 50) => { for (let i = 0; i < tries && !pred(); i++) await sleep(ms); };
const field = document.getElementById('speech-notes'), btn = document.querySelector('[data-cui-dictate-trigger="speech-notes"]');
btn.click(); await waitFor(() => field.getAttribute('data-state') === 'recording'); await sleep(200);
btn.click(); await waitFor(() => field.getAttribute('data-state') === 'idle' || field.getAttribute('data-state') === 'error'); await sleep(60);
return JSON.stringify({ value: field.value, state: field.getAttribute('data-state'), live: (document.getElementById('cui-dictate-status') || {}).textContent || '' });`, &got)

	if got.State != "idle" || !strings.Contains(got.Value, "mock-whisper docs-base") {
		t.Fatalf("BasePath /docs static export dictation failed: %+v", got)
	}
}
