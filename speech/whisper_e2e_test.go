package speech

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/chromedp"

	coreapp "github.com/DonaldMurillo/gofastr/core-ui/app"
	"github.com/DonaldMurillo/gofastr/core-ui/component"
	"github.com/DonaldMurillo/gofastr/core/middleware"
	"github.com/DonaldMurillo/gofastr/core/render"
	"github.com/DonaldMurillo/gofastr/core/router"
	"github.com/DonaldMurillo/gofastr/framework/uihost"
)

type demoScreen struct {
	body func() render.HTML
}

func (s demoScreen) Render() render.HTML { return s.body() }

var _ component.Component = demoScreen{}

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

func newChromeContext(t *testing.T, extraFlags ...chromedp.ExecAllocatorOption) (context.Context, context.CancelFunc) {
	t.Helper()
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.WSURLReadTimeout(60*time.Second),
		chromedp.WindowSize(1280, 900),
		chromedp.Flag("headless", true),
		chromedp.Flag("disable-gpu", true),
		chromedp.Flag("no-sandbox", true),
		chromedp.Flag("use-fake-ui-for-media-stream", true),
		chromedp.Flag("use-fake-device-for-media-stream", true),
		chromedp.Flag("autoplay-policy", "no-user-gesture-required"),
	)
	opts = append(opts, extraFlags...)
	allocCtx, allocCancel := chromedp.NewExecAllocator(context.Background(), opts...)
	ctx, cancel := chromedp.NewContext(allocCtx)
	timeoutCtx, timeoutCancel := context.WithTimeout(ctx, 90*time.Second)
	return timeoutCtx, func() {
		timeoutCancel()
		cancel()
		allocCancel()
	}
}

func startSpeechDemoServer(t *testing.T, p *Plugin) *httptest.Server {
	t.Helper()
	if err := p.Init(nil); err != nil {
		t.Fatalf("Init: %v", err)
	}
	coreApp := coreapp.NewApp("SpeechPluginTest")
	coreApp.RegisterScreen(coreapp.NewScreen("/", demoScreen{body: p.renderDemo}).WithTitle("Speech Demo"), nil)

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

	modelsFS := fstest.MapFS{
		"whisper-tiny.en/config.json": {Data: []byte(`{"tag":"plugin-ok"}`)},
	}
	p := New(
		WithModels(modelsFS),
		withWorkerOverride("speech-whisper-stub", []byte(stubSpeechWorkerJS)),
	)
	srv := startSpeechDemoServer(t, p)

	ctx, cancel := newChromeContext(t)
	defer cancel()

	if err := chromedp.Do(ctx,
		chromedp.Navigate(srv.URL+"/"),
		chromedp.Poll[chromedp.Void](`window.__gofastr && window.__gofastr.loadedModules && window.__gofastr.loadedModules.dictate`),
		chromedp.Evaluate[chromedp.Void](`window.__speechDemoResult = 'pending'; (async () => {
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  const field = document.getElementById('speech-notes');
  const btn = document.querySelector('[data-cui-dictate-trigger="speech-notes"]');
  const customCount = document.querySelectorAll('[data-cui-dictate-trigger="speech-custom"]').length;

  btn.click();
  await sleep(300);
  btn.click();
  for (let i = 0; i < 60 && field.getAttribute('data-state') !== 'idle' && field.getAttribute('data-state') !== 'error'; i++) {
    await sleep(50);
  }
  await sleep(60);
  return JSON.stringify({
    value: field.value,
    state: field.getAttribute('data-state'),
    customCount,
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
		Value       string `json:"value"`
		State       string `json:"state"`
		CustomCount int    `json:"customCount"`
		Live        string `json:"live"`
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

	p := New(
		WithRuntime(os.DirFS(runtimeDir)),
		WithModels(os.DirFS(modelDir)),
	)
	srv := startSpeechDemoServer(t, p)

	ctx, cancel := newChromeContext(t,
		chromedp.Flag("use-file-for-fake-audio-capture", wavPath),
	)
	defer cancel()

	var externalURLs []string
	if err := chromedp.Listen(ctx, func(ev any) {
		if req, ok := ev.(*network.EventRequestWillBeSent); ok {
			u := req.Request.URL
			if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
				if !strings.HasPrefix(u, srv.URL) {
					externalURLs = append(externalURLs, u)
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
		chromedp.Poll[chromedp.Void](`window.__realWhisperResult !== 'pending'`),
	); err != nil {
		t.Fatalf("chromedp: %v", err)
	}
	raw, err := chromedp.Run(ctx, chromedp.Evaluate[string](`window.__realWhisperResult`))
	if err != nil {
		t.Fatalf("chromedp eval: %v", err)
	}
	if len(externalURLs) > 0 {
		t.Fatalf("unexpected external requests during offline Whisper run: %v", externalURLs)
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
