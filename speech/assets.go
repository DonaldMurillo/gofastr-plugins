package speech

import (
	_ "embed"

	"github.com/DonaldMurillo/gofastr/core-ui/registry"
)

//go:embed assets/whisper-worker.js
var whisperWorkerJS []byte

//go:embed assets/demo-custom.js
var demoCustomJS string

var _ = registry.RegisterBehavior(
	"speech-demo-custom",
	demoCustomJS,
	registry.Markers("[data-speech-custom-demo]"),
)
