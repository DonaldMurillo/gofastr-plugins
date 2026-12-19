package speech

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/DonaldMurillo/gofastr/core-ui/compute"
	"github.com/DonaldMurillo/gofastr/core-ui/widget"
)

func TestInitRequiresModelsAndRuntime(t *testing.T) {
	if err := New().Init(nil); err == nil || !strings.Contains(err.Error(), "WithModels") {
		t.Fatalf("expected WithModels error, got %v", err)
	}
	models := fstest.MapFS{"whisper-tiny.en/config.json": {Data: []byte(`{}`)}}
	if err := New(WithModels(models)).Init(nil); err == nil || !strings.Contains(err.Error(), "WithRuntime") {
		t.Fatalf("expected WithRuntime error, got %v", err)
	}
}

func TestManifestDeclaresMicrophoneRequirement(t *testing.T) {
	m := New().Manifest()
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
	runtimeFS := fstest.MapFS{
		"transformers.web.min.js":     {Data: []byte("export const env = {};")},
		"ort-wasm-simd-threaded.wasm": {Data: []byte("\x00asm\x01\x00\x00\x00")},
	}
	modelsFS := fstest.MapFS{
		"whisper-base/config.json": {Data: []byte(`{"model_type":"whisper"}`)},
	}

	p := New(
		WithRuntime(runtimeFS),
		WithModels(modelsFS),
		WithModel("whisper-base"),
		WithLanguage("es"),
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
	if timeoutMS, hasTimeout := asset.TimeoutMS(); !hasTimeout || timeoutMS != 0 {
		t.Fatalf("TimeoutMS=(%d,%v) want (0,true) (NoTimeout)", timeoutMS, hasTimeout)
	}

	// Verify compute FS serves runtime & model files with proper headers.
	recJS := httptest.NewRecorder()
	widget.ServeComputeAsset(recJS, httptest.NewRequest(http.MethodGet, "/__gofastr/compute/"+RuntimeFSName+"/transformers.web.min.js", nil))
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
	widget.ServeComputeAsset(recWASM, httptest.NewRequest(http.MethodGet, "/__gofastr/compute/"+RuntimeFSName+"/ort-wasm-simd-threaded.wasm", nil))
	if recWASM.Code != http.StatusOK || recWASM.Header().Get("Content-Type") != "application/wasm" {
		t.Fatalf("runtime wasm status=%d ct=%q", recWASM.Code, recWASM.Header().Get("Content-Type"))
	}

	recModel := httptest.NewRecorder()
	widget.ServeComputeAsset(recModel, httptest.NewRequest(http.MethodGet, "/__gofastr/compute/"+ModelsFSName+"/whisper-base/config.json", nil))
	if recModel.Code != http.StatusOK || !strings.Contains(recModel.Body.String(), "whisper") {
		t.Fatalf("model config status=%d body=%q", recModel.Code, recModel.Body.String())
	}

	// Verify #gofastr-dictate JSON payload.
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
	if got.Config.RuntimeBase != "/__gofastr/compute/"+RuntimeFSName+"/" ||
		got.Config.ModelsBase != "/__gofastr/compute/"+ModelsFSName+"/" {
		t.Fatalf("unexpected bases: %+v", got.Config)
	}
}
