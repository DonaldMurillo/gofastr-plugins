package speech

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	coreapp "github.com/DonaldMurillo/gofastr/core-ui/app"
	"github.com/DonaldMurillo/gofastr/core/middleware"
	"github.com/DonaldMurillo/gofastr/core/router"
	"github.com/DonaldMurillo/gofastr/framework"
	"github.com/DonaldMurillo/gofastr/framework/static"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
)

const stubSpeechWorkerJS = `
self.onmessage = async (event) => {
  const { id, fn, payload } = event.data || {};
  if (fn !== 'transcribe') {
    self.postMessage({ id, ok: false, error: 'unexpected fn' });
    return;
  }
  const cfg = payload && payload.config || {};
  const res = await fetch(cfg.modelsBase + payload.model + '/config.json');
  if (!res.ok) {
    self.postMessage({ id, ok: false, error: 'model missing: ' + res.status });
    return;
  }
  const meta = await res.json();
  const samples = payload.audio instanceof ArrayBuffer ? new Float32Array(payload.audio) : null;
  if (!samples || samples.length === 0) {
    self.postMessage({ id, ok: false, error: 'empty audio' });
    return;
  }
  self.postMessage({ id, ok: true, result: { text: 'hello from ' + meta.tag } });
};`

const mockTransformersJS = `
export const env = {
  allowRemoteModels: true,
  allowLocalModels: false,
  useBrowserCache: true,
  useWasmCache: true,
  localModelPath: '',
  backends: { onnx: { wasm: {} } },
};
let loads = 0;
let running = false;
export async function pipeline(task, model, opts) {
  loads++;
  if (opts && typeof opts.progress_callback === 'function') {
    opts.progress_callback({ status: 'download', file: 'config.json', progress: 50 });
  }
  await new Promise((r) => setTimeout(r, 40));
  const res = await fetch(env.localModelPath + model + '/config.json');
  if (!res.ok) throw new Error('config fetch failed: ' + res.status);
  const cfg = await res.json();
  return async (samples, callOpts) => {
    if (running) throw new Error('Session already started');
    running = true;
    try {
      await new Promise((r) => setTimeout(r, 30));
      return {
        text: 'mock-whisper ' + cfg.tag + ' loads=' + loads + ' samples=' + samples.length + (callOpts && callOpts.language ? ' lang=' + callOpts.language : ''),
      };
    } finally {
      running = false;
    }
  };
}
`

var (
	speechChromeOnce sync.Once
	speechChromeRoot context.Context
	speechChromeErr  error
	speechChromeKill context.CancelFunc
	speechAllocKill  context.CancelFunc
)

func closeSharedSpeechChrome() {
	if speechChromeKill != nil {
		speechChromeKill()
	}
	if speechAllocKill != nil {
		speechAllocKill()
	}
}

func defaultSpeechChromeOpts() []chromedp.ExecAllocatorOption {
	return append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.WSURLReadTimeout(60*time.Second),
		chromedp.WindowSize(1280, 900),
		chromedp.Flag("headless", true),
		chromedp.Flag("disable-gpu", true),
		chromedp.Flag("no-sandbox", true),
		chromedp.Flag("disable-background-timer-throttling", true),
		chromedp.Flag("disable-renderer-backgrounding", true),
		chromedp.Flag("disable-backgrounding-occluded-windows", true),
		chromedp.Flag("use-fake-ui-for-media-stream", true),
		chromedp.Flag("use-fake-device-for-media-stream", true),
		chromedp.Flag("autoplay-policy", "no-user-gesture-required"),
	)
}

func newChromeContext(t *testing.T, extraFlags ...chromedp.ExecAllocatorOption) (context.Context, context.CancelFunc) {
	t.Helper()
	if len(extraFlags) > 0 {
		opts := append(defaultSpeechChromeOpts(), extraFlags...)
		allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(), opts...)
		ctx, cancel := chromedp.NewContext(allocCtx)
		timeoutCtx, timeoutCancel := context.WithTimeout(ctx, 90*time.Second)
		return timeoutCtx, func() {
			timeoutCancel()
			cancel()
			allocCancel()
		}
	}
	speechChromeOnce.Do(func() {
		allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(), defaultSpeechChromeOpts()...)
		browserCtx, browserCancel := chromedp.NewContext(allocCtx)
		if err := chromedp.Do(browserCtx); err != nil {
			browserCancel()
			allocCancel()
			speechChromeErr = err
			return
		}
		speechChromeRoot, speechChromeKill, speechAllocKill = browserCtx, browserCancel, allocCancel
	})
	if speechChromeErr != nil {
		t.Fatalf("shared chrome start: %v", speechChromeErr)
	}
	tabCtx, tabCancel := chromedp.NewContext(speechChromeRoot)
	timeoutCtx, timeoutCancel := context.WithTimeout(tabCtx, 90*time.Second)
	return timeoutCtx, func() {
		timeoutCancel()
		tabCancel()
	}
}

func startSpeechDemoServer(t *testing.T, p *Plugin) *httptest.Server {
	t.Helper()
	if err := p.Init(nil); err != nil {
		t.Fatalf("Init: %v", err)
	}
	coreApp := coreapp.NewApp("SpeechPluginTest")
	coreApp.RegisterScreen(coreapp.NewScreen("/", p.DemoScreen()).WithTitle("Speech Demo"), nil)

	host := uihost.New(coreApp)
	r := router.New()
	host.Mount(r)
	handler := middleware.SecurityHeaders(middleware.SecurityHeadersConfig{
		PermissionsPolicy: "geolocation=(), microphone=(self), camera=()",
	})(r)
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func TestSpeechPluginDemoE2E(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping browser E2E under -short")
	}
	resetPluginStateForTest(t)

	modelsFS := fstest.MapFS{
		"whisper-tiny.en/config.json": {Data: []byte(`{"tag":"plugin-ok"}`)},
	}
	p := New(
		WithModels(modelsFS),
		withWorkerOverride("speech-whisper-stub", []byte(stubSpeechWorkerJS)),
		WithFSNames(uniqueFSName("speech-demo-rt"), uniqueFSName("speech-demo-md")),
	)
	srv := startSpeechDemoServer(t, p)

	ctx, cancel := newChromeContext(t)
	defer cancel()

	if err := chromedp.Do(ctx,
		chromedp.Navigate(srv.URL+"/"),
		chromedp.Poll[chromedp.Void](`window.__gofastr && window.__gofastr.loadedModules && window.__gofastr.loadedModules.dictate && window.__gofastr.loadedModules['speech-demo-custom']`),
		chromedp.Evaluate[chromedp.Void](`window.__speechDemoResult = 'pending'; (async () => {
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const waitFor = async (pred, tries = 120, ms = 50) => {
    for (let i = 0; i < tries && !pred(); i++) await sleep(ms);
    if (!pred()) throw new Error('waitFor timed out');
  };
  const field = document.getElementById('speech-notes');
  const btn = document.querySelector('[data-cui-dictate-trigger="speech-notes"]');
  const customField = document.getElementById('speech-custom');
  const customBtn = document.getElementById('speech-custom-trigger');
  const customCount = document.querySelectorAll('[data-cui-dictate-trigger="speech-custom"]').length;

  btn.click();
  await waitFor(() => field.getAttribute('data-state') === 'recording');
  await sleep(250);
  btn.click();
  await waitFor(() => field.getAttribute('data-state') === 'idle' || field.getAttribute('data-state') === 'error');
  await sleep(60);

  // Exercise the custom gofastr:dictate flow (timestamp interception + icon preservation).
  customBtn.click();
  await waitFor(() => customField.getAttribute('data-state') === 'recording');
  const recordingBadge = (document.getElementById('speech-custom-state') || {}).textContent || '';
  await sleep(250);
  customBtn.click();
  await waitFor(() => customField.getAttribute('data-state') === 'idle' || customField.getAttribute('data-state') === 'error');
  await sleep(60);

  const logEl = document.querySelector('#speech-custom-log code') || document.querySelector('#speech-custom-log pre');
  return JSON.stringify({
    value: field.value,
    state: field.getAttribute('data-state'),
    customCount,
    customValue: customField.value,
    customState: customField.getAttribute('data-state'),
    recordingBadge,
    idleBadge: (document.getElementById('speech-custom-state') || {}).textContent || '',
    customLog: logEl ? logEl.textContent : '',
    iconSpanPreserved: !!customBtn.querySelector('.fui-button__icon svg'),
    live: (document.getElementById('cui-dictate-status') || {}).textContent || '',
  });
})().then((r) => { window.__speechDemoResult = r; }, (e) => { window.__speechDemoResult = 'ERROR:' + e.message; });`),
		chromedp.Poll[chromedp.Void](`window.__speechDemoResult !== 'pending'`),
	); err != nil {
		t.Fatalf("chromedp: %v", err)
	}
	raw, err := chromedp.Run(ctx, chromedp.Evaluate[string](`window.__speechDemoResult`))
	if err != nil {
		t.Fatalf("chromedp eval: %v", err)
	}

	var got struct {
		Value             string `json:"value"`
		State             string `json:"state"`
		CustomCount       int    `json:"customCount"`
		CustomValue       string `json:"customValue"`
		CustomState       string `json:"customState"`
		RecordingBadge    string `json:"recordingBadge"`
		IdleBadge         string `json:"idleBadge"`
		CustomLog         string `json:"customLog"`
		IconSpanPreserved bool   `json:"iconSpanPreserved"`
		Live              string `json:"live"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("result JSON %q: %v", raw, err)
	}
	if got.CustomCount != 1 {
		t.Fatalf("custom trigger count=%d want 1", got.CustomCount)
	}
	if got.State != "idle" || got.Value != "hello from plugin-ok" {
		t.Fatalf("unexpected result: %+v", got)
	}
	if got.CustomState != "idle" || got.RecordingBadge != "recording" || got.IdleBadge != "idle" {
		t.Fatalf("unexpected custom state transitions: %+v", got)
	}
	if !strings.HasPrefix(got.CustomValue, "[") || !strings.Contains(got.CustomValue, "] hello from plugin-ok") {
		t.Fatalf("custom preventDefault timestamp prefix missing: %q", got.CustomValue)
	}
	if !strings.Contains(got.CustomLog, "intercepted (preventDefault)") {
		t.Fatalf("custom event log missing interception entry: %q", got.CustomLog)
	}
	if !got.IconSpanPreserved {
		t.Fatalf("setBtnText stripped .fui-button__icon wrapper from #speech-custom-trigger")
	}
}

// TestWhisperWorkerContractE2E exercises the real speech/assets/whisper-worker.js
// and WithDemoPage() on a real framework.App with a lightweight mock
// transformers.web.min.js module — verifying path validation (runtimeBase,
// modelsBase, model), failed-init eviction without chain poisoning, concurrent
// pipeline init dedup + inference serialization (no ONNX "Session already
// started"), session-cookie preservation on WithDemoPage(), and end-to-end
// dictation in CI without large ONNX weights.
func TestWhisperWorkerContractE2E(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping browser E2E under -short")
	}
	resetPluginStateForTest(t)

	runtimeFS := fstest.MapFS{
		"transformers.web.min.js":     {Data: []byte(mockTransformersJS)},
		"ort.webgpu.bundle.min.mjs":   {Data: []byte("export default {};")},
		"ort-wasm-simd-threaded.mjs":  {Data: []byte("export default {};")},
		"ort-wasm-simd-threaded.wasm": {Data: []byte("\x00asm\x01\x00\x00\x00")},
	}
	modelsFS := fstest.MapFS{
		"whisper-base/config.json":                              {Data: []byte(`{"tag":"real-worker"}`)},
		"whisper-base/onnx/encoder_model_quantized.onnx":        {Data: []byte("stub")},
		"whisper-base/onnx/decoder_model_merged_quantized.onnx": {Data: []byte("stub")},
	}

	app := framework.NewApp(
		framework.WithConfig(framework.AppConfig{Name: "SpeechContractTest"}),
		framework.WithSecurityHeaders(middleware.SecurityHeadersConfig{
			PermissionsPolicy: "geolocation=(), microphone=(self), camera=()",
		}),
	)
	p := New(
		WithRuntime(runtimeFS),
		WithModels(modelsFS),
		WithModel("whisper-base"),
		WithLanguage("es"),
		WithDemoPage(),
		WithFSNames(uniqueFSName("speech-contract-rt"), uniqueFSName("speech-contract-md")),
	)
	app.RegisterPlugin(p)
	if err := app.InitPlugins(); err != nil {
		t.Fatalf("InitPlugins: %v", err)
	}
	uiApp := coreapp.NewApp("SpeechContractHost")
	uihost.New(uiApp).Mount(app.Router())

	srv := httptest.NewServer(app.Router())
	t.Cleanup(srv.Close)

	// Verify WithDemoPage preserves Permissions-Policy and NEVER mints/clobbers __gofastr_session.
	resp, err := http.Get(srv.URL + DemoURL)
	if err != nil {
		t.Fatalf("GET %s: %v", DemoURL, err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s status=%d", DemoURL, resp.StatusCode)
	}
	if pp := resp.Header.Get("Permissions-Policy"); !strings.Contains(pp, "microphone=(self)") {
		t.Fatalf("Permissions-Policy=%q want microphone=(self)", pp)
	}
	if sc := resp.Header.Get("Set-Cookie"); sc != "" {
		t.Fatalf("WithDemoPage emitted Set-Cookie=%q, must not overwrite host session cookie", sc)
	}

	ctx, cancel := newChromeContext(t)
	defer cancel()

	if err := chromedp.Do(ctx,
		chromedp.Navigate(srv.URL+DemoURL),
		chromedp.Poll[chromedp.Void](`window.__gofastr && window.__gofastr.loadedModules && window.__gofastr.loadedModules.dictate`),
		chromedp.Evaluate[chromedp.Void](`window.__speechContract = 'pending'; (async () => {
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const c = window.__gofastr.compute;
  const cfg = JSON.parse(document.getElementById('gofastr-dictate').textContent);

  // 1) Reject untrusted runtimeBase, modelsBase, dot-segment base, and traversal model names.
  let badRuntimeErr = '';
  try {
    await c.task(cfg.worker, 'transcribe', {
      audio: new Float32Array([0.1, 0.2]).buffer,
      model: 'whisper-base',
      config: { runtimeBase: 'https://evil.example/', modelsBase: cfg.config.modelsBase },
    });
  } catch (e) { badRuntimeErr = e.message; }

  let badModelsErr = '';
  try {
    await c.task(cfg.worker, 'transcribe', {
      audio: new Float32Array([0.1, 0.2]).buffer,
      model: 'whisper-base',
      config: { runtimeBase: cfg.config.runtimeBase, modelsBase: '/__gofastr/compute/.' },
    });
  } catch (e) { badModelsErr = e.message; }

  let badModelErr = '';
  try {
    await c.task(cfg.worker, 'transcribe', {
      audio: new Float32Array([0.1, 0.2]).buffer,
      model: '../etc/passwd',
      config: cfg.config,
    });
  } catch (e) { badModelErr = e.message; }

  // 2) Failed pipeline load (404 model) evicts cleanly and does NOT poison pipelineInitChain.
  let missingModelErr = '';
  try {
    await c.task(cfg.worker, 'transcribe', {
      audio: new Float32Array([0.1, 0.2]).buffer,
      model: 'does-not-exist',
      config: cfg.config,
    });
  } catch (e) { missingModelErr = e.message; }

  // 3) Concurrent calls for the same pipeline share one init AND serialize inference
  //    (mockTransformersJS throws "Session already started" if two runs overlap).
  const a1 = new Float32Array([0.1, 0.2, 0.3]);
  const a2 = new Float32Array([0.4, 0.5, 0.6]);
  const [r1, r2] = await Promise.all([
    c.task(cfg.worker, 'transcribe', { audio: a1.buffer, model: 'whisper-base', language: 'es', config: cfg.config }, { transfer: [a1.buffer] }),
    c.task(cfg.worker, 'transcribe', { audio: a2.buffer, model: 'whisper-base', language: 'es', config: cfg.config }, { transfer: [a2.buffer] }),
  ]);

  // 4) Full demo page mic click works end-to-end through the real worker.
  const field = document.getElementById('speech-notes');
  const btn = document.querySelector('[data-cui-dictate-trigger="speech-notes"]');
  btn.click();
  for (let i = 0; i < 60 && field.getAttribute('data-state') !== 'recording'; i++) {
    await sleep(25);
  }
  await sleep(250);
  btn.click();
  for (let i = 0; i < 60 && field.getAttribute('data-state') !== 'idle' && field.getAttribute('data-state') !== 'error'; i++) {
    await sleep(50);
  }
  return JSON.stringify({
    badRuntimeErr,
    badModelsErr,
    badModelErr,
    missingModelErr,
    r1: r1.text,
    r2: r2.text,
    demoVal: field.value,
    demoState: field.getAttribute('data-state'),
  });
})().then((r) => { window.__speechContract = r; }, (e) => { window.__speechContract = 'ERROR:' + e.message; });`),
		chromedp.Poll[chromedp.Void](`window.__speechContract !== 'pending'`),
	); err != nil {
		t.Fatalf("chromedp: %v", err)
	}
	raw, err := chromedp.Run(ctx, chromedp.Evaluate[string](`window.__speechContract`))
	if err != nil {
		t.Fatalf("chromedp eval: %v", err)
	}
	var got struct {
		BadRuntimeErr   string `json:"badRuntimeErr"`
		BadModelsErr    string `json:"badModelsErr"`
		BadModelErr     string `json:"badModelErr"`
		MissingModelErr string `json:"missingModelErr"`
		R1              string `json:"r1"`
		R2              string `json:"r2"`
		DemoVal         string `json:"demoVal"`
		DemoState       string `json:"demoState"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("result JSON %q: %v", raw, err)
	}
	if !strings.Contains(got.BadRuntimeErr, "invalid config.runtimeBase") {
		t.Fatalf("badRuntimeErr=%q", got.BadRuntimeErr)
	}
	if !strings.Contains(got.BadModelsErr, "invalid config.modelsBase") {
		t.Fatalf("badModelsErr=%q", got.BadModelsErr)
	}
	if !strings.Contains(got.BadModelErr, "invalid model name") {
		t.Fatalf("badModelErr=%q", got.BadModelErr)
	}
	if !strings.Contains(got.MissingModelErr, "404") {
		t.Fatalf("missingModelErr=%q", got.MissingModelErr)
	}
	// loads=2 because the first missing-model call incremented loads=1 before failing and evicting,
	// and the two concurrent valid calls shared a single second init (loads=2).
	if !strings.Contains(got.R1, "loads=2") || !strings.Contains(got.R2, "loads=2") || !strings.Contains(got.R1, "lang=es") {
		t.Fatalf("concurrent dedup/serialization failed: r1=%q r2=%q", got.R1, got.R2)
	}
	if got.DemoState != "idle" || !strings.Contains(got.DemoVal, "mock-whisper real-worker loads=2") {
		t.Fatalf("demo dictation failed: state=%q val=%q", got.DemoState, got.DemoVal)
	}
}

// TestRealWhisperWASMTranscriptionE2E runs real on-device Whisper WASM
// inference in headless Chrome with zero external network requests.
//
// Provide local assets via environment variables (fetched with
// speech/scripts/fetch-runtime.sh and speech/scripts/fetch-model.sh):
//
//	GOFASTR_SPEECH_RUNTIME_DIR=/path/to/speech-runtime
//	GOFASTR_SPEECH_MODEL_DIR=/path/to/speech-models
//	GOFASTR_SPEECH_WAV=/path/to/hello.wav
func TestRealWhisperWASMTranscriptionE2E(t *testing.T) {
	runtimeDir := os.Getenv("GOFASTR_SPEECH_RUNTIME_DIR")
	modelDir := os.Getenv("GOFASTR_SPEECH_MODEL_DIR")
	wavPath := os.Getenv("GOFASTR_SPEECH_WAV")
	if runtimeDir == "" || modelDir == "" || wavPath == "" {
		t.Skip("set GOFASTR_SPEECH_RUNTIME_DIR, GOFASTR_SPEECH_MODEL_DIR, and GOFASTR_SPEECH_WAV to run real Whisper WASM E2E")
	}
	resetPluginStateForTest(t)

	p := New(
		WithRuntime(os.DirFS(runtimeDir)),
		WithModels(os.DirFS(modelDir)),
		WithFSNames(uniqueFSName("speech-real-rt"), uniqueFSName("speech-real-md")),
	)
	srv := startSpeechDemoServer(t, p)

	ctx, cancel := newChromeContext(t,
		chromedp.Flag("use-file-for-fake-audio-capture", wavPath),
		// Enforce process-level offline network isolation across page AND dedicated workers.
		chromedp.Flag("host-resolver-rules", "MAP * ~NOTFOUND, EXCLUDE 127.0.0.1, EXCLUDE localhost"),
	)
	defer cancel()

	var (
		extMu        sync.Mutex
		externalURLs []string
	)
	if err := chromedp.Listen(ctx, func(ev any) {
		if req, ok := ev.(*network.EventRequestWillBeSent); ok {
			u := req.Request.URL
			if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
				if u != srv.URL && !strings.HasPrefix(u, srv.URL+"/") {
					extMu.Lock()
					externalURLs = append(externalURLs, u)
					extMu.Unlock()
				}
			}
		}
	}); err != nil {
		t.Fatalf("chromedp.Listen: %v", err)
	}

	if _, err := chromedp.Call(ctx, network.Enable, network.EnableParams{}); err != nil {
		t.Fatalf("network.Enable: %v", err)
	}
	if err := chromedp.Do(ctx,
		chromedp.Navigate(srv.URL+"/"),
		chromedp.Poll[chromedp.Void](`window.__gofastr && window.__gofastr.loadedModules && window.__gofastr.loadedModules.dictate`),
		chromedp.Evaluate[chromedp.Void](`window.__realWhisperResult = 'pending'; (async () => {
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const field = document.getElementById('speech-notes');
  const btn = document.querySelector('[data-cui-dictate-trigger="speech-notes"]');
  btn.click();
  await sleep(2200);
  btn.click();
  for (let i = 0; i < 600 && field.getAttribute('data-state') !== 'idle' && field.getAttribute('data-state') !== 'error'; i++) {
    await sleep(100);
  }
  await sleep(100);
  return JSON.stringify({
    value: field.value,
    state: field.getAttribute('data-state'),
    live: (document.getElementById('cui-dictate-status') || {}).textContent || '',
  });
})().then((r) => { window.__realWhisperResult = r; }, (e) => { window.__realWhisperResult = 'ERROR:' + e.message; });`),
		chromedp.Poll[chromedp.Void](`window.__realWhisperResult !== 'pending'`, chromedp.WithPollingTimeout(65*time.Second)),
	); err != nil {
		t.Fatalf("chromedp: %v", err)
	}
	raw, err := chromedp.Run(ctx, chromedp.Evaluate[string](`window.__realWhisperResult`))
	if err != nil {
		t.Fatalf("chromedp eval: %v", err)
	}
	extMu.Lock()
	leaked := append([]string(nil), externalURLs...)
	extMu.Unlock()
	if len(leaked) > 0 {
		t.Fatalf("unexpected external requests during offline Whisper run: %v", leaked)
	}
	var got struct {
		Value string `json:"value"`
		State string `json:"state"`
		Live  string `json:"live"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("result JSON %q: %v", raw, err)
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
	rtFS := fstest.MapFS{
		"transformers.web.min.js":     {Data: []byte(mockTransformersJS)},
		"ort.webgpu.bundle.min.mjs":   {Data: []byte("export default {};")},
		"ort-wasm-simd-threaded.mjs":  {Data: []byte("export default {};")},
		"ort-wasm-simd-threaded.wasm": {Data: []byte("\x00asm\x01\x00\x00\x00")},
	}
	mdFS := fstest.MapFS{
		"whisper-tiny.en/config.json":                              {Data: []byte(`{"tag":"docs-base"}`)},
		"whisper-tiny.en/onnx/encoder_model_quantized.onnx":        {Data: []byte("stub")},
		"whisper-tiny.en/onnx/decoder_model_merged_quantized.onnx": {Data: []byte("stub")},
	}
	p := New(
		WithRuntime(rtFS),
		WithModels(mdFS),
		WithFSNames(uniqueFSName("speech-bp-rt"), uniqueFSName("speech-bp-md")),
	)
	if err := p.Init(nil); err != nil {
		t.Fatalf("Init: %v", err)
	}
	app := coreapp.NewApp("SpeechBasePathSSG")
	app.RegisterScreen(coreapp.NewScreen("/", p.DemoScreen()).WithTitle("Speech Static"), nil)

	out := t.TempDir()
	host := uihost.New(app)
	if _, err := (&static.Builder{Host: host, OutDir: out, BasePath: "/docs"}).Build(context.Background()); err != nil {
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

	if err := chromedp.Do(ctx,
		chromedp.Navigate(srv.URL+"/docs/"),
		chromedp.Poll[chromedp.Void](`window.__gofastr && window.__gofastr.loadedModules && window.__gofastr.loadedModules.dictate`),
		chromedp.Evaluate[chromedp.Void](`window.__bpResult = 'pending'; (async () => {
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const waitFor = async (pred, tries = 120, ms = 50) => {
    for (let i = 0; i < tries && !pred(); i++) await sleep(ms);
  };
  const field = document.getElementById('speech-notes');
  const btn = document.querySelector('[data-cui-dictate-trigger="speech-notes"]');
  btn.click();
  await waitFor(() => field.getAttribute('data-state') === 'recording');
  await sleep(200);
  btn.click();
  await waitFor(() => field.getAttribute('data-state') === 'idle' || field.getAttribute('data-state') === 'error');
  await sleep(60);
  return JSON.stringify({
    value: field.value,
    state: field.getAttribute('data-state'),
    live: (document.getElementById('cui-dictate-status') || {}).textContent || '',
  });
})().then((r) => { window.__bpResult = r; }, (e) => { window.__bpResult = 'ERROR:' + e.message; });`),
		chromedp.Poll[chromedp.Void](`window.__bpResult !== 'pending'`),
	); err != nil {
		t.Fatalf("chromedp: %v", err)
	}
	raw, err := chromedp.Run(ctx, chromedp.Evaluate[string](`window.__bpResult`))
	if err != nil {
		t.Fatalf("chromedp eval: %v", err)
	}
	var got struct {
		Value string `json:"value"`
		State string `json:"state"`
		Live  string `json:"live"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("result JSON %q: %v", raw, err)
	}
	if got.State != "idle" || !strings.Contains(got.Value, "mock-whisper docs-base") {
		t.Fatalf("BasePath /docs static export dictation failed: %+v", got)
	}
}
