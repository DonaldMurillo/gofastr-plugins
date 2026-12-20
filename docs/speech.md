# Speech-to-text dictation (`speech`)

On-device Whisper speech-to-text dictation for GoFastr apps.

Audio never leaves the user's device, and every JavaScript, WebAssembly, and
ONNX model file is served same-origin from `/__gofastr/compute/...` under
GoFastr's strict worker CSP.

## Architecture

GoFastr core owns all reusable dictation plumbing:

- **`core-ui/compute`:** ES module workers (`RegisterWorkerWithOptions`),
  `NoTimeout`, progress frames, transferable `ArrayBuffer` payloads, and
  read-only asset trees (`RegisterFS`).
- **`framework/ui` `dictate` behaviour:** microphone capture (`getUserMedia` +
  `MediaRecorder`), 16 kHz mono resampling, cursor insertion, `input` event
  dispatch, `data-state` / `aria-busy` / `aria-pressed`, polite live-region
  announcements, and the kit mic button template (zero bespoke CSS).

This plugin supplies only:

1. The Whisper ES module compute worker (`speech/assets/whisper-worker.js`).
2. `compute.RegisterFS` wiring for the pinned Transformers.js + ONNX Runtime
   Web runtime (`speech-runtime`) and app-supplied Whisper ONNX weights
   (`speech-models`).
3. The `#gofastr-dictate` JSON data block so any `ui.TextField` or
   `ui.TextArea` with `Dictate: true` works automatically.

## 1. Fetch the runtime and a Whisper model

Keep the multi-megabyte ONNX Runtime WASM binary and model weights out of git.
Fetch the pinned runtime and default `whisper-tiny.en` model locally (or bake
them into your container image / `embed.FS` at build time):

```sh
./speech/scripts/fetch-runtime.sh ./speech-runtime
./speech/scripts/fetch-model.sh ./speech-models whisper-tiny.en
```

## 2. Mount the plugin and open the microphone policy

```go
app.RegisterPlugin(speech.New(
    speech.WithRuntime(os.DirFS("./speech-runtime")),
    speech.WithModels(os.DirFS("./speech-models")),
    // Optional overrides:
    // speech.WithModel("whisper-base"),
    // speech.WithLanguage("es"),
))
```

GoFastr's `SecurityHeaders` middleware closes `microphone=()` by default. Open
it for your own origin:

```go
// For framework.NewApp:
app := framework.NewApp(
    framework.WithSecurityHeaders(middleware.SecurityHeadersConfig{
        PermissionsPolicy: "geolocation=(), microphone=(self), camera=()",
    }),
)

// Or when wrapping a standalone router:
handler := middleware.SecurityHeaders(middleware.SecurityHeadersConfig{
    PermissionsPolicy: "geolocation=(), microphone=(self), camera=()",
})(r)
```

## 3. Enable dictation on fields

```go
ui.TextArea(ui.TextAreaConfig{
    Name:    "notes",
    Label:   "Notes",
    Dictate: true,
})
```

To place the mic trigger button manually:

```go
ui.Cluster(ui.ClusterConfig{},
    ui.TextField(ui.TextFieldConfig{ID: "note", Name: "note", Label: "Note", Dictate: true}),
    ui.Button(ui.ButtonConfig{
        Label:      "Dictate",
        Icon:       icons.Mic,
        IconOnly:   true,
        Variant:    ui.ButtonGhost,
        ExtraAttrs: html.Attrs{"data-cui-dictate-trigger": "note"},
    }),
)
```

## 4. Running the real Whisper WASM E2E test

```sh
GOFASTR_SPEECH_RUNTIME_DIR="$PWD/speech-runtime" \
GOFASTR_SPEECH_MODEL_DIR="$PWD/speech-models" \
GOFASTR_SPEECH_WAV="$PWD/hello.wav" \
go test -v ./speech -run TestRealWhisperWASMTranscriptionE2E
```
